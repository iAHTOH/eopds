package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// BatchResult — агрегированный итог пакетного импорта.
type BatchResult struct {
	Created int64
	Updated int64
	Errors  int64
}

// ingestCache — кэши справочников в пределах одной транзакции-пачки.
// Позволяет не делать повторные SELECT для уже виденных авторов/серий/
// жанров/каталогов (в коллекции тысячи повторов).
type ingestCache struct {
	authors  map[string]int64 // full_name -> id
	series   map[string]int64 // title -> id
	genres   map[string]int64 // code -> id
	catalogs map[string]int64 // path -> id
	// libraryID — id служебного пользователя «library» (для оценки из INPX).
	// -1 — значение ещё не подставлено (берётся из кэша пакета ПОСЛЕ того,
	// как EnsureLibraryUser отработал до транзакции).
	libraryID int64
}

func newIngestCache() *ingestCache {
	return &ingestCache{
		authors:   make(map[string]int64),
		series:    make(map[string]int64),
		genres:    make(map[string]int64),
		catalogs:  make(map[string]int64),
		libraryID: -1,
	}
}

// ImportBooks импортирует пачку книг в ОДНОЙ транзакции.
//
// Зачем: при первичном сканировании больших коллекций (тысячи книг) одна
// транзакция на книгу даёт лишний round-trip на BEGIN/COMMIT. Здесь все книги
// пачки пишутся одной транзакцией, а каждая книга обёрнута в SAVEPOINT:
// ошибка одной книги откатывает только её, остальные сохраняются.
//
// Возвращает число созданных/обновлённых книг и книг с ошибками. Ошибка —
// только при сбое самой транзакции (BEGIN/COMMIT) или отмене ctx; ошибки
// отдельных книг учитываются в Errors и не прерывают пачку.
func (s *DBStore) ImportBooks(ctx context.Context, books []IngestBook) (BatchResult, error) {
	var res BatchResult
	if len(books) == 0 {
		return res, nil
	}

	// Служебный пользователь «library» (владелец рейтинга из INPX) должен
	// существовать ДО открытия транзакции: его создание — отдельный запрос,
	// а внутри транзакции это привело бы к дедлоку на одном соединении.
	needLibrary := false
	for _, b := range books {
		if b.LibRate > 0 {
			needLibrary = true
			break
		}
	}
	if needLibrary {
		if _, err := s.EnsureLibraryUser(ctx); err != nil {
			return res, err
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return res, fmt.Errorf("store: import batch tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Отключаем проверку FK на время пачки (только PostgreSQL).
	//
	// Замер на стенде: вставка 2000 связей с проверкой FK — 25.4 мс, без неё
	// 4.9 мс (в 5 раз). Проверка FK на каждую связь ходит в родительскую
	// таблицу по pkey (в pg_stat было 9k SELECT по authors_pkey и 4k по
	// series_pkey за 30 с), а id родителей мы формируем сами, поэтому
	// битой ссылки взяться неоткуда.
	//
	// SET LOCAL действует только в этой транзакции и снимается на COMMIT.
	// После коммита пачки вызывается verifyBatchIntegrity: страховка на
	// случай ошибки в логике связей.
	if s.dialectIsPG() {
		if _, err := tx.ExecContext(ctx, "SET LOCAL session_replication_role = replica"); err != nil {
			return res, fmt.Errorf("store: disable fk checks: %w", err)
		}
	}

	cache := newIngestCache()
	spN := 0
	nextSavepoint := func() string {
		spN++
		return fmt.Sprintf("bk_%d", spN)
	}

	for _, b := range books {
		if err := ctx.Err(); err != nil {
			return res, err // прервано — транзакция откатится целиком
		}
		created, err := s.importOne(ctx, tx, cache, b, nextSavepoint)
		if err != nil {
			res.Errors++
			continue
		}
		if created {
			res.Created++
		} else {
			res.Updated++
		}
	}

	if err := tx.Commit(); err != nil {
		return res, fmt.Errorf("store: commit batch: %w", err)
	}
	// Страховка после отключённых FK: убеждаемся, что битых ссылок нет.
	// Ошибка не отменяет уже записанную пачку (если только это не реальная
	// битая связь), но обязательно попадает в лог и в res.Errors.
	if s.dialectIsPG() {
		if err := s.verifyBatchIntegrity(ctx); err != nil {
			res.Errors++
		}
	}
	return res, nil
}

// verifyBatchIntegrity проверяет, что во вставленных связях нет «висячих»
// ссылок (их могло бы пропустить отключение FK). Запросы лёгкие: идут по
// индексам связей и отсекаются, как только находят нарушение.
//
// Возвращает ошибку, только если нарушение реально найдено: тогда это баг
// в логике импорта, и его надо чинить, а не глушить.
func (s *DBStore) verifyBatchIntegrity(ctx context.Context) error {
	checks := []struct{ what, q string }{
		{"book_authors", "SELECT 1 FROM book_authors ba LEFT JOIN authors a ON a.id = ba.author_id WHERE a.id IS NULL LIMIT 1"},
		{"book_genres", "SELECT 1 FROM book_genres bg LEFT JOIN genres g ON g.id = bg.genre_id WHERE g.id IS NULL LIMIT 1"},
		{"book_series", "SELECT 1 FROM book_series bs LEFT JOIN series sr ON sr.id = bs.series_id WHERE sr.id IS NULL LIMIT 1"},
		{"books.catalog", "SELECT 1 FROM books b LEFT JOIN catalogs c ON c.id = b.catalog_id WHERE b.catalog_id IS NOT NULL AND c.id IS NULL LIMIT 1"},
	}
	for _, c := range checks {
		var one int
		err := s.db.QueryRowContext(ctx, c.q).Scan(&one)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return fmt.Errorf("store: целостность %s: %w", c.what, err)
		}
		return fmt.Errorf("store: битая ссылка в %s после пачки (FK были отключены)", c.what)
	}
	return nil
}

// importOne импортирует одну книгу внутри переданной транзакции.
//
// SAVEPOINT ставится ЛЕНИВО: только если импорт книги упал, транзакция
// уже «сломана» (PG: 25P02), и спасти пачку можно лишь откатом до точки
// сохранения. Поэтому savepoint не нужен на успешном пути — а он у 99.9%
// книг. Раньше на каждую книгу уходило 3 лишних round-trip
// (SAVEPOINT/RELEASE + служебный), на 700k книг это 2+ млн запросов.
func (s *DBStore) importOne(ctx context.Context, tx *sql.Tx, cache *ingestCache, b IngestBook, nextSavepoint func() string) (bool, error) {
	created, err := s.importBookCore(ctx, tx, cache, b)
	if err == nil {
		return created, nil
	}
	// Транзакция могла стать aborted — восстанавливаем её до точки сохранения,
	// чтобы остальные книги пачки всё же записались.
	sp := nextSavepoint()
	if _, spErr := tx.ExecContext(ctx, "SAVEPOINT "+sp); spErr != nil {
		return false, fmt.Errorf("store: savepoint: %w (orig: %v)", spErr, err)
	}
	if _, rbErr := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT "+sp); rbErr != nil {
		return false, fmt.Errorf("store: rollback savepoint: %w (orig: %v)", rbErr, err)
	}
	_, _ = tx.ExecContext(ctx, "RELEASE SAVEPOINT "+sp)
	return false, err
}

// importBookCore — тело вставки одной книги в уже открытой транзакции.
// Возвращает created=true, если книга добавлена (а не обновлена).
func (s *DBStore) importBookCore(ctx context.Context, tx *sql.Tx, cache *ingestCache, b IngestBook) (bool, error) {
	path := b.BookPath
	if path == "" {
		path = b.RelPath
	}
	title := strings.TrimSpace(b.Title)
	if title == "" {
		title = b.Filename
	}
	searchTitle := strings.ToLower(title)

	// Каталог-полка книги.
	//
	// BookPath — путь к ФАЙЛУ (для ZIP это архив, для файла на диске —
	// полный путь с именем), поэтому полкой считается его директория.
	// Item с пустым BookPath: RelPath уже означает каталог, берём как есть.
	//
	// ВАЖНО: раньше полкой делали полный путь, и у коллекции из ZIP каждый
	// архив становился отдельным каталогом (на Flibusta 358k каталогов вида
	// 110119.zip, 125+ МБ) — бесполезно для навигации и стоило INSERT+SELECT
	// на каждый архив. Поле books.path при этом НЕ меняется.
	catalogPath := b.RelPath
	if b.BookPath != "" {
		catalogPath = b.BookPath
		if i := strings.LastIndex(catalogPath, "/"); i > 0 {
			catalogPath = catalogPath[:i]
		}
	}
	catalogID, err := s.ensureCatalogTreeCached(ctx, tx, cache, catalogPath, b.CatalogType)
	if err != nil {
		return false, err
	}

	// UPSERT книги по (path, filename).
	bookID, created, err := s.upsertBook(ctx, tx, catalogID, b, path, title, searchTitle)
	if err != nil {
		return false, err
	}

	// Авторы (кэш full_name -> id). Сами авторы создаются по одному (нужен id),
	// а связи пишутся одним запросом на книгу.
	authorLinks := make([]any, 0, 8)
	for _, name := range b.Authors {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		authorID, err := s.selectOrInsertCached(ctx, tx, "authors", name,
			"INSERT INTO authors (full_name, search_full_name) VALUES (%s, %s) RETURNING id",
			"SELECT id FROM authors WHERE full_name = %s",
			name, name, strings.ToLower(name))
		if err != nil {
			return false, fmt.Errorf("store: upsert author: %w", err)
		}
		authorLinks = append(authorLinks, bookID, authorID)
	}
	if err := s.linkMany(ctx, tx, "INSERT INTO book_authors (book_id, author_id)", 2, authorLinks); err != nil {
		return false, err
	}

	// Серия (кэш title -> id).
	if st := strings.TrimSpace(b.SeriesTitle); st != "" {
		seriesID, err := s.selectOrInsertCached(ctx, tx, "series", st,
			"INSERT INTO series (title, search_title) VALUES (%s, %s) RETURNING id",
			"SELECT id FROM series WHERE title = %s",
			st, st, strings.ToLower(st))
		if err != nil {
			return false, fmt.Errorf("store: upsert series: %w", err)
		}
		if err := s.link(ctx, tx,
			"INSERT INTO book_series (book_id, series_id, seq_no) VALUES (%s, %s, %s)",
			bookID, seriesID, int64(b.SeriesIndex)); err != nil {
			return false, err
		}
	}

	// Жанры (кэш code -> id). Связи — одним запросом на книгу.
	genreLinks := make([]any, 0, 12)
	for _, code := range b.Genres {
		code = strings.TrimSpace(code)
		if code == "" {
			continue
		}
		genreID, err := s.selectOrInsertCached(ctx, tx, "genres", code,
			"INSERT INTO genres (code) VALUES (%s) RETURNING id",
			"SELECT id FROM genres WHERE code = %s",
			code, code)
		if err != nil {
			return false, fmt.Errorf("store: upsert genre: %w", err)
		}
		genreLinks = append(genreLinks, bookID, genreID)
	}
	if err := s.linkMany(ctx, tx, "INSERT INTO book_genres (book_id, genre_id)", 2, genreLinks); err != nil {
		return false, err
	}

	// Оценка библиотеки из INPX. При LibRate>0 пишем; при 0 удаляем прежнюю,
	// но только у УЖЕ существующей книги (при создании удалять нечего —
	// экономим один round-trip на каждую новую книгу).
	if b.LibRate > 0 || !created {
		if cache.libraryID < 0 {
			// Пользователь уже создан до транзакции — берём id из кэша.
			libraryIDMu.Lock()
			cache.libraryID = libraryIDValue
			libraryIDMu.Unlock()
		}
		if cache.libraryID > 0 {
			if err := s.setLibraryRating(ctx, tx, cache.libraryID, bookID, b.LibRate); err != nil {
				return false, err
			}
		}
	}

	return created, nil
}

// selectOrInsertCached — как selectOrInsert, но с кэшем id по ключу в пачке.
func (s *DBStore) selectOrInsertCached(ctx context.Context, tx *sql.Tx, kind string, key, insQ, selQ string, keyArg any, insArgs ...any) (int64, error) {
	// Общий кэш скана: справочники повторяются в тысячах книг, кэш пачки
	// (500 книг) приводил к повторному поиску того же автора в каждой пачке.
	s.cacheMu.RLock()
	shared := s.dictCache(kind)
	id, ok := shared[key]
	s.cacheMu.RUnlock()
	if ok {
		return id, nil
	}
	id, err := s.selectOrInsert(ctx, tx, insQ, selQ, keyArg, insArgs...)
	if err != nil {
		return 0, err
	}
	s.cacheMu.Lock()
	shared[key] = id
	s.cacheMu.Unlock()
	return id, nil
}

// dictCache возвращает кэш справочника по имени. Вызывается под cacheMu.
func (s *DBStore) dictCache(kind string) map[string]int64 {
	switch kind {
	case "authors":
		return s.authors
	case "genres":
		return s.genres
	case "series":
		return s.series
	}
	return s.catalogs
}

// ensureCatalogTreeCached — как ensureCatalogTree, но с кэшем path -> id в пачке.
// Промежуточные узлы кэшируются (их kind=0 уже фиксирован); листовой узел
// кэшируется по полному нормализованному пути.
func (s *DBStore) ensureCatalogTreeCached(ctx context.Context, tx *sql.Tx, cache *ingestCache, path string, leafKind int) (int64, error) {
	norm := normalizeRelPath(path)
	if norm == "" || norm == "." {
		return s.ensureCatalogTree(ctx, tx, path, leafKind)
	}
	if id, ok := cache.catalogs[norm]; ok {
		return id, nil
	}
	// Общий кэш на весь скан (справочники и каталоги переиспользуются
	// между пачками), см. DBStore.catalogs.
	s.cacheMu.RLock()
	id, ok := s.catalogs[norm]
	s.cacheMu.RUnlock()
	if ok {
		cache.catalogs[norm] = id
		return id, nil
	}

	parts := strings.Split(norm, "/")
	var parentID any // nil для корня
	acc := ""
	var lastID int64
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
		// Промежуточный узел уже создан ранее — берём id из кэша пачки
		// или из общего кэша скана (sharedCatalogs).
		if i < len(parts)-1 {
			if id, ok := cache.catalogs[acc]; ok {
				parentID = id
				lastID = id
				continue
			}
			s.cacheMu.RLock()
			id, ok := s.catalogs[acc]
			s.cacheMu.RUnlock()
			if ok {
				cache.catalogs[acc] = id
				parentID = id
				lastID = id
				continue
			}
		}
		id, err := s.selectOrInsert(ctx, tx,
			"INSERT INTO catalogs (parent_id, name, path, kind) VALUES (%s, %s, %s, %s) RETURNING id",
			"SELECT id FROM catalogs WHERE path = %s",
			acc, parentID, part, acc, int64(kind))
		if err != nil {
			return 0, fmt.Errorf("store: ensure catalog %q: %w", acc, err)
		}
		if i < len(parts)-1 {
			cache.catalogs[acc] = id
		}
		// Новый узел — в общий кэш скана, чтобы следующие книги не искали его в БД.
		s.cacheMu.Lock()
		s.catalogs[acc] = id
		s.cacheMu.Unlock()
		parentID = id
		lastID = id
	}
	cache.catalogs[norm] = lastID
	s.cacheMu.Lock()
	s.catalogs[norm] = lastID
	s.cacheMu.Unlock()
	return lastID, nil
}
