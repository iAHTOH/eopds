package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	meta "github.com/iAHTOH/eopds/internal/media/metadata"
)

type IngestBook struct {
	Missing              meta.MissingFields
	LegacyFilename       string // прежний ключ вложенного ZIP-элемента, если имя было однозначным
	RestrictExistingOnly bool
	RestrictionKnown     bool // источник явно задаёт статус доступа
	CatalogType          int
	RelPath              string
	BookPath             string
	Filename             string
	Format               string
	Size                 int64
	// ContentKey — ключ содержимого книги (internal/media/contentkey).
	// Пусто, если источник его не знает (INPX-индекс): тогда книга
	// опознаётся по паре path/filename, как раньше.
	ContentKey  string
	Title       string
	Lang        string
	DocDate     string
	Annotation  string
	Authors     []string
	Genres      []string
	SeriesTitle string
	SeriesIndex int
	// AnnotationUnavailable отмечает источник, в котором нет поля аннотации.
	// При обновлении книги такой импорт сохраняет аннотацию из БД.
	AnnotationUnavailable bool
	// LibRate — рейтинг библиотеки из INPX в шкале 0..10 (0 — нет оценки).
	// Сохраняется системной оценкой в book_ratings, отдельно от пользователей.
	LibRate int
	// Restricted — книга с ограниченным доступом: карточка видна, скачивание
	// только при праве пользователя (users.allow_adult, в UI - "Ограничено").
	Restricted bool
}

var errBookNotImported = errors.New("no book needed a restriction update")

type IngestResult struct {
	BookID  int64
	Created bool // true — книга добавлена, false — обновлена существующая
}

// ImportBook вставляет/обновляет одну книгу со связями (idempotent).
// Тонкая обёртка над ImportBooks: одна книга = пачка из одного элемента.
// Уникальность книги — по (path, filename). Авторы — по full_name, серии —
// по title, жанры — по code. Повторный импорт обновляет запись (idempotent).
func (s *DBStore) ImportBook(ctx context.Context, b IngestBook) (IngestResult, error) {
	// Для одиночной книги вам нужен её BookID — поэтому выполняем в своей
	// транзакции и достаём id. ImportBooks возвращает только агрегаты.
	// Служебный пользователь «library» создаётся до транзакции (см. ImportBooks).
	if b.LibRate > 0 {
		if _, err := s.EnsureLibraryUser(ctx); err != nil {
			return IngestResult{}, err
		}
	} else if b.Missing&meta.MissingLibraryRating == 0 {
		s.libraryUserIDOrZero(ctx)
	}
	s.genreMu.RLock()
	defer s.genreMu.RUnlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return IngestResult{}, fmt.Errorf("store: import tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	genreIDs, err := importGenreIDs(ctx, tx)
	if err != nil {
		return IngestResult{}, err
	}

	cache := newIngestCache()
	bookID, created, err := s.importBookCore(ctx, tx, cache, b, genreIDs)
	if err != nil {
		return IngestResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return IngestResult{}, fmt.Errorf("store: commit book: %w", err)
	}
	s.publishIngestCache(cache)
	s.InvalidateLibraryCache()
	return IngestResult{BookID: bookID, Created: created}, nil
}

// ensureCatalogTree строит иерархию каталогов для пути контейнера книги и
// возвращает id непосредственного контейнера.
//
// Путь нормализуется (слэши, без "./"/".."). Каждый компонент пути — узел
// catalogs с parent_id на предыдущий уровень, path = накопленный путь,
// name = компонент. Тип (kind): leafKind применяется к ПОСЛЕДНЕМУ узлу
// (1 = zip), остальные — 0 (папки). Пустой путь/"./" → корневой каталог.
func (s *DBStore) ensureCatalogTree(ctx context.Context, tx *sql.Tx, path string, leafKind int) (int64, error) {
	path = normalizeRelPath(path)
	if path == "" || path == "." {
		return s.selectOrInsert(ctx, tx,
			"INSERT INTO catalogs (parent_id, name, path, kind) VALUES (NULL, %s, %s, 0) RETURNING id",
			"SELECT id FROM catalogs WHERE path = %s",
			".", ".", ".")
	}

	parts := strings.Split(path, "/")
	var parentID any // nil для корня
	acc := ""
	for i, part := range parts {
		if acc == "" {
			acc = part
		} else {
			acc = acc + "/" + part
		}
		kind := 0
		if i == len(parts)-1 {
			kind = leafKind
		}
		id, err := s.selectOrInsert(ctx, tx,
			"INSERT INTO catalogs (parent_id, name, path, kind) VALUES (%s, %s, %s, %s) RETURNING id",
			"SELECT id FROM catalogs WHERE path = %s",
			acc, parentID, part, acc, int64(kind))
		if err != nil {
			return 0, fmt.Errorf("store: ensure catalog %q: %w", acc, err)
		}
		parentID = id
	}
	return parentID.(int64), nil
}

// normalizeRelPath приводит путь к виду "a/b/c": прямые слэши, без ведущих/хвостовых
// слэшей, без ".", без "..". Backslash трактуется как разделитель.
func normalizeRelPath(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	var out []string
	for _, seg := range strings.Split(p, "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
			continue
		}
		out = append(out, seg)
	}
	return strings.Join(out, "/")
}

// upsertBook вставляет книгу или обновляет существующую.
//
// Порядок поиска: сначала (path, filename) — та же книга на прежнем месте
// или книга, добавленная до появления ключей содержимого; затем content_key
// (см. internal/media/contentkey) — книга переехала либо это её дубликат.
// Переезд обновляет путь у существующей записи: books.id и привязанные к
// нему полка, закладки, оценки, отзывы и прогресс чтения остаются целы.
// Дубликат (тот же ключ, файл на прежнем месте) новую книгу не создаёт.
func (s *DBStore) upsertBook(ctx context.Context, tx *sql.Tx, catalogID int64, b IngestBook, path, title, searchTitle string) (id int64, created, manualGenres bool, err error) {
	var existingID int64
	selQ := fmt.Sprintf("SELECT id FROM books WHERE path = %s AND filename = %s", s.ph(1), s.ph(2))
	err = tx.QueryRowContext(ctx, selQ, path, b.Filename).Scan(&existingID)
	if errors.Is(err, sql.ErrNoRows) && b.LegacyFilename != "" {
		err = tx.QueryRowContext(ctx, selQ, path, b.LegacyFilename).Scan(&existingID)
	}
	if errors.Is(err, sql.ErrNoRows) && b.ContentKey != "" {
		keyID, keyManual, moved, kerr := s.bookByContentKey(ctx, tx, b.ContentKey, path, b.Filename)
		if kerr != nil {
			return 0, false, false, kerr
		}
		switch {
		case keyID != 0 && !moved:
			// Дубликат: книга с тем же содержимым уже есть, файл на старом
			// месте. Новую запись не создаём, путь не меняем.
			return keyID, false, keyManual, nil
		case keyID != 0:
			// Переезд: путь уже обновлён, метаданные обновим ниже.
			existingID, err = keyID, nil
		}
	}
	switch {
	case err == nil:
		var annotation any = b.Annotation
		if b.AnnotationUnavailable {
			annotation = nil
		}
		var restricted any
		if b.RestrictionKnown || b.Restricted {
			restricted = restrictedFlag(b.Restricted)
		}
		var updateTitle, updateSearchTitle, updateLangCode, updateDate, updateLanguage any = title, searchTitle, langCodeOf(searchTitle), b.DocDate, b.Lang
		if b.Missing&meta.MissingTitle != 0 {
			updateTitle, updateSearchTitle, updateLangCode = nil, nil, nil
		}
		if b.Missing&meta.MissingDocDate != 0 {
			updateDate = nil
		}
		if b.Missing&meta.MissingLanguage != 0 {
			updateLanguage = nil
		}
		// Ключ содержимого ставим, только если он свободен: если ключ уже
		// занят другой книгой, оставляем как есть (уникальный индекс).
		keyToSet := s.freeContentKey(ctx, tx, b.ContentKey, existingID)
		updQ := fmt.Sprintf(
			"UPDATE books SET title = COALESCE(%s, title), search_title = COALESCE(%s, search_title), format = %s, size_bytes = %s, "+
				"annotation = COALESCE(%s, annotation), docdate = COALESCE(%s, docdate), lang = COALESCE(%s, lang), lang_code = COALESCE(%s, lang_code), restricted = COALESCE(%s, restricted), "+
				"content_key = COALESCE(NULLIF(%s, ''), content_key), "+
				"updated_at = CURRENT_TIMESTAMP, path = %s, filename = %s, catalog_id = %s WHERE id = %s RETURNING genres_manual",
			s.ph(1), s.ph(2), s.ph(3), s.ph(4), s.ph(5), s.ph(6), s.ph(7), s.ph(8), s.ph(9), s.ph(10), s.ph(11), s.ph(12), s.ph(13), s.ph(14))
		var manual int
		if err := tx.QueryRowContext(ctx, updQ, updateTitle, updateSearchTitle, b.Format, b.Size,
			annotation, updateDate, updateLanguage, updateLangCode, restricted, keyToSet, path, b.Filename, catalogID, existingID).Scan(&manual); err != nil {
			return 0, false, false, fmt.Errorf("store: update book: %w", err)
		}
		return existingID, false, manual != 0, nil
	case errors.Is(err, sql.ErrNoRows):
		keyToSet := s.freeContentKey(ctx, tx, b.ContentKey, 0)
		insQ := fmt.Sprintf(
			"INSERT INTO books (catalog_id, filename, path, format, size_bytes, title, search_title, "+
				"annotation, docdate, lang, lang_code, restricted, content_key) "+
				"VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s) RETURNING id",
			s.ph(1), s.ph(2), s.ph(3), s.ph(4), s.ph(5), s.ph(6), s.ph(7), s.ph(8), s.ph(9), s.ph(10), s.ph(11), s.ph(12), s.ph(13))
		var id int64
		if err := tx.QueryRowContext(ctx, insQ, catalogID, b.Filename, path, b.Format, b.Size,
			title, searchTitle, b.Annotation, b.DocDate, b.Lang, langCodeOf(searchTitle),
			restrictedFlag(b.Restricted), keyToSet).Scan(&id); err != nil {
			return 0, false, false, fmt.Errorf("store: insert book: %w", err)
		}
		return id, true, false, nil
	default:
		return 0, false, false, fmt.Errorf("store: lookup book: %w", err)
	}
}

// bookByContentKey ищет книгу по ключу содержимого и решает, что это:
// переезд (файл на прежнем месте отсутствует — запись переносится на новый
// путь) или дубликат (файл на месте — путь остаётся прежним).
// Возвращает id книги (0 — книги с таким ключом нет).
func (s *DBStore) bookByContentKey(ctx context.Context, tx *sql.Tx, key, path, filename string) (id int64, manualGenres, moved bool, err error) {
	q := fmt.Sprintf("SELECT id, path, filename, genres_manual FROM books WHERE content_key = %s", s.ph(1))
	var oldPath, oldFilename string
	var manual int
	err = tx.QueryRowContext(ctx, q, key).Scan(&id, &oldPath, &oldFilename, &manual)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, false, nil
	}
	if err != nil {
		return 0, false, false, fmt.Errorf("store: lookup book by content key: %w", err)
	}
	if oldPath == path && oldFilename == filename {
		return id, manual != 0, true, nil
	}
	if s.bookFileExists(oldPath, oldFilename) {
		// Файл на прежнем месте — значит, встретился дубликат.
		return id, manual != 0, false, nil
	}
	upd := fmt.Sprintf("UPDATE books SET path = %s, filename = %s, updated_at = CURRENT_TIMESTAMP WHERE id = %s", s.ph(1), s.ph(2), s.ph(3))
	if _, err := tx.ExecContext(ctx, upd, path, filename, id); err != nil {
		return 0, false, false, fmt.Errorf("store: move book to new path: %w", err)
	}
	return id, manual != 0, true, nil
}

// bookFileExists проверяет, что файл книги ещё лежит на месте.
// Нужен, чтобы отличить переезд от дубликата: у дубликата оригинал на месте.
func (s *DBStore) bookFileExists(path, filename string) bool {
	if s.libRoot == "" {
		// Корень библиотеки не задан (тесты, нестандартная установка):
		// считаем, что файл на месте, и путь не переносим.
		return true
	}
	base := s.diskBookPath(path)
	if fi, err := os.Stat(filepath.Join(base, filepath.FromSlash(filename))); err == nil && !fi.IsDir() {
		return true
	}
	// Книга внутри ZIP: filename — путь записи, а на диске лежит архив.
	if fi, err := os.Stat(base); err == nil && fi.Mode().IsRegular() {
		return true
	}
	return false
}

// freeContentKey возвращает ключ, который можно записать в книгу id (0 —
// новая книга): пустой, если ключ никому не принадлежит или принадлежит ей.
func (s *DBStore) freeContentKey(ctx context.Context, tx *sql.Tx, key string, id int64) string {
	if key == "" {
		return ""
	}
	q := fmt.Sprintf("SELECT id FROM books WHERE content_key = %s", s.ph(1))
	var owner int64
	switch err := tx.QueryRowContext(ctx, q, key).Scan(&owner); {
	case errors.Is(err, sql.ErrNoRows):
		return key
	case err == nil && (id == 0 || owner == id):
		return key
	default:
		return ""
	}
}

// selectOrInsert ищет запись по ключу (selQ с ключом keyArg); если нет —
// вставляет через insQ (insArgs) и возвращает id. Порядок «сначала SELECT»
// безопасен для PG (в отличие от INSERT→error→SELECT в aborted-транзакции).
func (s *DBStore) selectOrInsert(ctx context.Context, tx *sql.Tx, insQ, selQ string, keyArg any, insArgs ...any) (int64, error) {
	// Подставляем %s -> актуальные плейсхолдеры ($1.. для PG, ? для SQLite).
	insQ = s.bind(insQ, len(insArgs))
	selQ = s.bind(selQ, 1)
	var id int64
	err := tx.QueryRowContext(ctx, selQ, keyArg).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("store: select: %w", err)
	}
	insQ = strings.Replace(insQ, " RETURNING ", " ON CONFLICT DO NOTHING RETURNING ", 1)
	if err := tx.QueryRowContext(ctx, insQ, insArgs...).Scan(&id); err != nil {
		// Конкурентная вставка уже создала запись.
		if errors.Is(err, sql.ErrNoRows) {
			if err2 := tx.QueryRowContext(ctx, selQ, keyArg).Scan(&id); err2 != nil {
				return 0, fmt.Errorf("store: select after conflict: %w", err2)
			}
			return id, nil
		}
		return 0, err
	}
	return id, nil
}

// link выполняет вставку связи, игнорируя дубликаты (PK).
// Использует ON CONFLICT DO NOTHING: в PostgreSQL нельзя «проглотить» ошибку
// внутри транзакции (она станет aborted), поэтому конфликт разрешает сам SQL.
func (s *DBStore) link(ctx context.Context, tx *sql.Tx, q string, args ...any) error {
	q = s.bind(q, len(args))
	q += " ON CONFLICT DO NOTHING"
	if _, err := tx.ExecContext(ctx, q, args...); err != nil {
		return fmt.Errorf("store: link: %w", err)
	}
	return nil
}

// linkMany вставляет несколько связей одним запросом (VALUES (...), (...)).
// cols — число колонок в строке, rows — значения подряд.
// Один round-trip вместо N: у книги обычно 2-4 автора и 2-5 жанров, и на
// 700k книг построчные вставки давали миллионы лишних обращений к БД.
func (s *DBStore) linkMany(ctx context.Context, tx *sql.Tx, head string, cols int, rows []any) error {
	if len(rows) == 0 {
		return nil
	}
	if cols <= 0 || len(rows)%cols != 0 {
		return fmt.Errorf("store: linkMany: %d значений на %d колонок", len(rows), cols)
	}
	n := len(rows) / cols

	var q strings.Builder
	q.WriteString(head)
	q.WriteString(" VALUES ")
	for i := 0; i < n; i++ {
		if i > 0 {
			q.WriteString(", ")
		}
		q.WriteByte('(')
		for j := 0; j < cols; j++ {
			if j > 0 {
				q.WriteString(", ")
			}
			q.WriteString(s.ph(i*cols + j + 1))
		}
		q.WriteByte(')')
	}
	q.WriteString(" ON CONFLICT DO NOTHING")
	if _, err := tx.ExecContext(ctx, q.String(), rows...); err != nil {
		return fmt.Errorf("store: link many: %w", err)
	}
	return nil
}

// bind заменяет %s на плейсхолдеры по порядку (PG: $1.., SQLite: ?).
// n — число аргументов в запросе.
func (s *DBStore) bind(query string, n int) string {
	parts := strings.Split(query, "%s")
	if len(parts)-1 != n {
		// Число %s не совпало с аргументами — оставить как есть (ошибка проявится).
		return query
	}
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString(parts[i])
		b.WriteString(s.ph(i + 1))
	}
	b.WriteString(parts[n])
	return b.String()
}

// langCodeOf вычисляет код набора первого символа заголовка:
// 1 — кириллица, 2 — латиница, 3 — цифра, 9 — прочее (как в старом web-интерфейсе).
func langCodeOf(title string) int {
	for _, r := range title {
		switch {
		case r == ' ' || r == '\t' || r == '"' || r == '\'' || r == '«' || r == '“':
			continue // пропускаем обёртки/пробелы
		case r >= 'а' && r <= 'я', r >= 'А' && r <= 'Я', r == 'ё', r == 'Ё',
			r >= '\u0400' && r <= '\u04FF':
			return 1
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			return 2
		case r >= '0' && r <= '9':
			return 3
		default:
			return 9
		}
	}
	return 9
}

// PruneCatalogs удаляет каталоги, у которых нет книг и нет дочерних каталогов
// (папки, пропавшие с диска). Повторяется до стабилизации: удаление листьев
// может опустошить и их родителей. Возвращает число удалённых узлов.
func (s *DBStore) PruneCatalogs(ctx context.Context) (int64, error) {
	var total int64
	// План: анти-джойны (NOT EXISTS) вместо NOT IN с DISTINCT-подзапросами.
	// NOT IN по 700k+ строк заставляет СУБД строить полные множества и
	// сканировать таблицу целиком (наблюдалось >4 минут на одной итерации),
	// NOT EXISTS использует индексы books.catalog_id и catalogs.parent_id.
	for {
		// Удаляем листья: без книг и без детей.
		// SQLite не поддерживает алиас таблицы в DELETE FROM, поэтому
		// ссылаемся на полное имя таблицы внутри подзапросов.
		q := s.bind("DELETE FROM catalogs WHERE NOT EXISTS "+
			"(SELECT 1 FROM books b WHERE b.catalog_id = catalogs.id) "+
			"AND NOT EXISTS (SELECT 1 FROM catalogs ch WHERE ch.parent_id = catalogs.id)", 0)
		res, err := s.db.ExecContext(ctx, q)
		if err != nil {
			return total, fmt.Errorf("store: prune catalogs: %w", err)
		}
		n, _ := res.RowsAffected()
		total += n
		if n > 0 {
			s.rootCatalogs.clear()
		}
		if n == 0 {
			break
		}
	}
	return total, nil
}

// restrictedFlag переводит флаг ограниченного доступа в значение колонки
// books.restricted (smallint: 0 - обычная книга, 1 - доступ ограничен).
func restrictedFlag(v bool) int {
	if v {
		return 1
	}
	return 0
}
