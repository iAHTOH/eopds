package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/iAHTOH/eopds/internal/platform/config"
)

// Резервная копия хранит только пользовательские данные: то, что внёс
// человек и что нельзя получить повторным сканированием библиотеки.
// Книги, авторы, жанры, серии, обложки и прочие результаты сканирования в
// копию не попадают.
//
// Ссылки на книги в копии хранятся не по books.id (после переустановки и
// сканирования идентификаторы будут другими), а по ключу содержимого
// (books.content_key): префикс "k:" — ключ содержимого, префикс "f:" —
// путь и имя файла (книга, для которой ключ ещё не посчитан).
//
// Книги в копии представлены скелетами: ключ, путь, имя файла, формат и
// размер. Это позволяет восстановить полки, закладки, оценки и отзывы
// сразу, до сканирования; при первом скане метаданные книги подтянутся в
// её же запись (см. upsertBook: поиск по content_key).
const (
	// UserDataFormat — имя формата файла копии.
	UserDataFormat = "eopds-userdata"
	// UserDataFormatVersion — версия формата.
	UserDataFormatVersion = 1
)

// SkeletonBook — книга в копии без метаданных: только опознание.
type SkeletonBook struct {
	ContentKey   string    `json:"content_key,omitempty"`
	Path         string    `json:"path"`
	Filename     string    `json:"filename"`
	Format       string    `json:"format,omitempty"`
	SizeBytes    int64     `json:"size_bytes,omitempty"`
	ManualGenres bool      `json:"manual_genres,omitempty"`
	Restricted   bool      `json:"restricted,omitempty"`
	AddedAt      time.Time `json:"added_at,omitempty"`
}

// DataTable — таблица пользовательских данных как есть: колонки и строки.
// В таблицах, ссылающихся на книги, колонка book_id заменена на book_key.
type DataTable struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
	Rows    [][]any  `json:"rows"`
}

// BookGenreRef — жанр, проставленный книге вручную.
type BookGenreRef struct {
	BookKey string `json:"book_key"`
	Genre   string `json:"genre"`
}

// GenreAliasRef — привязка группы жанров к жанру каталога.
type GenreAliasRef struct {
	Alias string `json:"alias"`
	Genre string `json:"genre"`
}

// SnapshotFile — пользовательский файл из каталога конфигурации
// (аватары, картинка главной страницы). Path — относительный путь.
type SnapshotFile struct {
	Path string `json:"path"`
	Data []byte `json:"data"`
}

// UserData — снимок пользовательских данных.
type UserData struct {
	Format        string          `json:"format"`
	FormatVersion int             `json:"format_version"`
	CreatedAt     time.Time       `json:"created_at"`
	AppVersion    string          `json:"app_version,omitempty"`
	SchemaVersion int             `json:"schema_version,omitempty"`
	Instance      string          `json:"instance,omitempty"`
	Books         []SkeletonBook  `json:"books"`
	BookGenres    []BookGenreRef  `json:"book_genres,omitempty"`
	GenreAliases  []GenreAliasRef `json:"genre_aliases,omitempty"`
	Tables        []DataTable     `json:"tables"`
	Files         []SnapshotFile  `json:"files,omitempty"`
}

// BookCount — число книг в снимке (для отчётов).
func (u *UserData) BookCount() int { return len(u.Books) }

// RowCount — число строк пользовательских таблиц в снимке.
func (u *UserData) RowCount() int {
	n := 0
	for i := range u.Tables {
		n += len(u.Tables[i].Rows)
	}
	return n
}

// dbQuerier — общий интерфейс *sql.DB и *sql.Tx для операций восстановления.
type dbQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	PrepareContext(ctx context.Context, query string) (*sql.Stmt, error)
}

// userDataTable описывает пользовательскую таблицу. bookKey — в таблице
// есть ссылка на книгу (book_id), в копии она заменяется на book_key.
type userDataTable struct {
	name    string
	bookKey bool
}

// userDataTables — таблицы копии в порядке вставки при восстановлении
// (с учётом внешних ключей: сначала users, затем зависящие от них).
var userDataTables = []userDataTable{
	{name: "users"},
	{name: "settings"},
	{name: "mail_smtp"},
	{name: "branding"},
	{name: "genre_groups"},
	{name: "invites"},
	{name: "registration_requests"},
	{name: "user_subscriptions"},
	{name: "bookshelf", bookKey: true},
	{name: "bookmarks", bookKey: true},
	{name: "book_ratings", bookKey: true},
	{name: "book_comments", bookKey: true},
	{name: "downloads", bookKey: true},
	{name: "dm_conversations"},
	{name: "dm_participants"},
	{name: "dm_messages"},
	{name: "dm_notifications"},
	{name: "telegram_accounts"},
	{name: "whatsapp_accounts"},
	{name: "whatsapp_addresses"},
}

// bookRef — ссылка на книгу в копии: ключ содержимого, а для книги без
// ключа — путь и имя файла.
func bookRef(contentKey, path, filename string) string {
	if contentKey != "" {
		return "k:" + contentKey
	}
	return "f:" + path + "/" + filename
}

// UserDataDump собирает снимок пользовательских данных.
func (s *DBStore) UserDataDump(ctx context.Context) (*UserData, error) {
	out := &UserData{
		Format:        UserDataFormat,
		FormatVersion: UserDataFormatVersion,
		CreatedAt:     time.Now().UTC(),
	}
	if v, err := s.SchemaVersion(ctx); err == nil {
		out.SchemaVersion = v
	}

	used := make(map[int64]bool)
	refs := make(map[int64]string)
	for _, t := range userDataTables {
		dt, ids, err := s.dumpTable(ctx, t)
		if err != nil {
			return nil, err
		}
		for id := range ids {
			used[id] = true
		}
		out.Tables = append(out.Tables, dt)
	}
	books, err := s.dumpBooks(ctx, used)
	if err != nil {
		return nil, err
	}
	if err := s.bookRefs(ctx, used, books, refs); err != nil {
		return nil, err
	}
	for ti := range out.Tables {
		dt := &out.Tables[ti]
		idx := -1
		for i, c := range dt.Columns {
			if c == "book_key" {
				idx = i
			}
		}
		if idx < 0 {
			continue
		}
		for ri, row := range dt.Rows {
			if id, ok := toInt64(row[idx]); ok {
				if ref, ok := refs[id]; ok {
					dt.Rows[ri][idx] = ref
					continue
				}
			}
			dt.Rows[ri][idx] = ""
		}
	}
	out.Books = books
	if out.BookGenres, err = s.dumpBookGenres(ctx); err != nil {
		return nil, err
	}
	if out.GenreAliases, err = s.dumpGenreAliases(ctx); err != nil {
		return nil, err
	}
	return out, nil
}

// dumpTable вычитывает таблицу целиком. Возвращает также множество
// идентификаторов книг, на которые она ссылается.
func (s *DBStore) dumpTable(ctx context.Context, t userDataTable) (DataTable, map[int64]bool, error) {
	dt := DataTable{Name: t.name}
	// Таблицы может не быть в этой базе: схема разных версий и установок
	// отличается (например, branding появилась позже). Такую таблицу просто
	// не выгружаем — восстанавливать в неё нечего.
	if !s.tableExists(ctx, s.db, t.name) {
		return dt, nil, nil
	}
	rows, err := s.db.QueryContext(ctx, "SELECT * FROM "+t.name)
	if err != nil {
		return dt, nil, fmt.Errorf("store: dump %s: %w", t.name, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return dt, nil, err
	}
	dt.Columns = append([]string(nil), cols...)
	bookIdx := -1
	for i, c := range cols {
		if c == "book_id" {
			bookIdx = i
			dt.Columns[i] = "book_key"
		}
	}
	ids := make(map[int64]bool)
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return dt, nil, fmt.Errorf("store: scan %s: %w", t.name, err)
		}
		if bookIdx >= 0 {
			if id, ok := toInt64(vals[bookIdx]); ok {
				ids[id] = true
			}
		}
		for i, v := range vals {
			vals[i] = dumpValue(v)
		}
		dt.Rows = append(dt.Rows, vals)
	}
	if err := rows.Err(); err != nil {
		return dt, nil, err
	}
	return dt, ids, nil
}

// dumpBooks собирает скелеты книг, на которые ссылаются пользовательские
// таблицы, и книги с жанрами, проставленными вручную.
func (s *DBStore) dumpBooks(ctx context.Context, used map[int64]bool) ([]SkeletonBook, error) {
	var out []SkeletonBook
	seen := make(map[int64]bool)
	collect := func(rows *sql.Rows) error {
		defer rows.Close()
		for rows.Next() {
			var (
				id                  int64
				key, path, filename sql.NullString
				format              sql.NullString
				size, manual, restr sql.NullInt64
				addedAt             any
			)
			if err := rows.Scan(&id, &key, &path, &filename, &format, &size, &manual, &restr, &addedAt); err != nil {
				return err
			}
			if seen[id] {
				continue
			}
			seen[id] = true
			b := SkeletonBook{
				ContentKey:   key.String,
				Path:         path.String,
				Filename:     filename.String,
				Format:       format.String,
				SizeBytes:    size.Int64,
				ManualGenres: manual.Int64 != 0,
				Restricted:   restr.Int64 != 0,
			}
			if t, ok := toTime(addedAt); ok {
				b.AddedAt = t
			}
			out = append(out, b)
		}
		return rows.Err()
	}

	ids := make([]int64, 0, len(used))
	for id := range used {
		ids = append(ids, id)
	}
	const batch = 500
	for start := 0; start < len(ids); start += batch {
		end := start + batch
		if end > len(ids) {
			end = len(ids)
		}
		args := make([]any, 0, end-start)
		marks := make([]string, 0, end-start)
		for i, id := range ids[start:end] {
			args = append(args, id)
			marks = append(marks, s.ph(i+1))
		}
		q := fmt.Sprintf("SELECT id, content_key, path, filename, format, size_bytes, genres_manual, restricted, added_at FROM books WHERE id IN (%s)", strings.Join(marks, ","))
		rows, err := s.db.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, fmt.Errorf("store: dump books: %w", err)
		}
		if err := collect(rows); err != nil {
			return nil, err
		}
	}
	rows, err := s.db.QueryContext(ctx, "SELECT id, content_key, path, filename, format, size_bytes, genres_manual, restricted, added_at FROM books WHERE genres_manual <> 0")
	if err != nil {
		return nil, fmt.Errorf("store: dump manual books: %w", err)
	}
	if err := collect(rows); err != nil {
		return nil, err
	}
	return out, nil
}

// bookRefs строит карту «id книги → ссылка» для скелетов.
func (s *DBStore) bookRefs(ctx context.Context, used map[int64]bool, books []SkeletonBook, refs map[int64]string) error {
	have := make(map[string]bool, len(books))
	for _, b := range books {
		have[bookRef(b.ContentKey, b.Path, b.Filename)] = true
	}
	ids := make([]int64, 0, len(used))
	for id := range used {
		ids = append(ids, id)
	}
	const batch = 500
	for start := 0; start < len(ids); start += batch {
		end := start + batch
		if end > len(ids) {
			end = len(ids)
		}
		args := make([]any, 0, end-start)
		marks := make([]string, 0, end-start)
		for i, id := range ids[start:end] {
			args = append(args, id)
			marks = append(marks, s.ph(i+1))
		}
		q := fmt.Sprintf("SELECT id, content_key, path, filename FROM books WHERE id IN (%s)", strings.Join(marks, ","))
		rows, err := s.db.QueryContext(ctx, q, args...)
		if err != nil {
			return fmt.Errorf("store: book refs: %w", err)
		}
		for rows.Next() {
			var id int64
			var key, path, filename sql.NullString
			if err := rows.Scan(&id, &key, &path, &filename); err != nil {
				rows.Close()
				return err
			}
			refs[id] = bookRef(key.String, path.String, filename.String)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}
	return nil
}

// dumpBookGenres — ручные жанры книг: ссылка на книгу и код жанра.
func (s *DBStore) dumpBookGenres(ctx context.Context) ([]BookGenreRef, error) {
	q := `SELECT b.content_key, b.path, b.filename, g.code
		FROM book_genres bg
		JOIN books b ON b.id = bg.book_id
		JOIN genres g ON g.id = bg.genre_id
		WHERE b.genres_manual <> 0`
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("store: dump book genres: %w", err)
	}
	defer rows.Close()
	var out []BookGenreRef
	for rows.Next() {
		var key, path, filename, code string
		if err := rows.Scan(&key, &path, &filename, &code); err != nil {
			return nil, err
		}
		out = append(out, BookGenreRef{BookKey: bookRef(key, path, filename), Genre: code})
	}
	return out, rows.Err()
}

// dumpGenreAliases — привязки групп жанров к жанрам каталога.
func (s *DBStore) dumpGenreAliases(ctx context.Context) ([]GenreAliasRef, error) {
	q := `SELECT ga.code, g.code FROM genre_aliases ga JOIN genres g ON g.id = ga.genre_id`
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("store: dump genre aliases: %w", err)
	}
	defer rows.Close()
	var out []GenreAliasRef
	for rows.Next() {
		var alias, code string
		if err := rows.Scan(&alias, &code); err != nil {
			return nil, err
		}
		out = append(out, GenreAliasRef{Alias: alias, Genre: code})
	}
	return out, rows.Err()
}

// RestoreUserData заменяет пользовательские данные содержимым снимка.
//
// Библиотека остаётся на месте: книги, авторы, жанры, каталоги и прочее,
// что делает сканирование, не трогается. Ссылки снимка на книги находятся
// по ключу содержимого (запасной вариант — путь и имя файла), а книги,
// которых в библиотеке нет, заводятся скелетами: их метаданные вернёт
// сканирование. Так восстановление не заставляет пересканировать
// библиотеку целиком и не теряет книги, появившиеся после копии.
func (s *DBStore) RestoreUserData(ctx context.Context, data *UserData) error {
	if data == nil || data.Format != UserDataFormat {
		return errors.New("store: файл не является копией пользовательских данных eopds")
	}
	if data.FormatVersion != UserDataFormatVersion {
		return fmt.Errorf("store: версия формата копии %d не поддерживается (нужна %d)",
			data.FormatVersion, UserDataFormatVersion)
	}

	// Восстановление заменяет пользовательские таблицы целиком, поэтому
	// сериализуем его с импортом/сканом и очисткой кэшей.
	s.prefetchMu.Lock()
	defer s.prefetchMu.Unlock()
	s.genreMu.Lock()
	defer s.genreMu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: restore: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := s.wipeUserData(ctx, tx); err != nil {
		return err
	}
	bookIDs, err := s.resolveRestoreBooks(ctx, tx, data.Books)
	if err != nil {
		return err
	}
	// Ручные жанры книг из копии заменяют прежний выбор целиком: сначала
	// помечаем книги и сносим их жанры, потом вставляем жанры снимка.
	if err := s.prepareManualGenres(ctx, tx, data.Books, bookIDs); err != nil {
		return err
	}
	for _, t := range userDataTables {
		dt := findTable(data.Tables, t.name)
		if dt == nil {
			continue
		}
		if err := s.insertTable(ctx, tx, t, dt, bookIDs); err != nil {
			return err
		}
	}
	if err := s.insertManualGenres(ctx, tx, data.BookGenres, bookIDs); err != nil {
		return err
	}
	if err := s.insertGenreAliases(ctx, tx, data.GenreAliases); err != nil {
		return err
	}
	if err := s.resetSequences(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: restore: commit: %w", err)
	}

	// Кэши держат прежние id и прежние настройки; сбрасываем только после
	// успешной фиксации транзакции.
	s.ResetIngestCaches()
	s.InvalidateLibraryCache()
	s.branding.clear()
	if root, err := s.GetSetting(ctx, "scan.library_root"); err == nil && root != "" {
		s.libRoot = root
	}
	return nil
}

// resolveRestoreBooks сопоставляет книги снимка с книгами библиотеки:
// находит их по ключу содержимого или по пути и имени файла, а недостающие
// заводит скелетами. Возвращает карту «ссылка снимка → id книги».
func (s *DBStore) resolveRestoreBooks(ctx context.Context, q dbQuerier, books []SkeletonBook) (map[string]int64, error) {
	ids := make(map[string]int64, len(books))
	var missing []SkeletonBook
	for _, b := range books {
		ref := bookRef(b.ContentKey, b.Path, b.Filename)
		id, err := s.findBookForRestore(ctx, q, b)
		if err != nil {
			return nil, err
		}
		if id > 0 {
			ids[ref] = id
			continue
		}
		missing = append(missing, b)
	}
	if len(missing) == 0 {
		return ids, nil
	}
	created, err := s.insertSkeletons(ctx, q, missing)
	if err != nil {
		return nil, err
	}
	for ref, id := range created {
		ids[ref] = id
	}
	return ids, nil
}

// findBookForRestore ищет книгу библиотеки, которой соответствует книга
// снимка: сначала по ключу содержимого, затем по пути и имени файла.
// 0 — книги нет.
func (s *DBStore) findBookForRestore(ctx context.Context, db dbQuerier, b SkeletonBook) (int64, error) {
	var id int64
	if b.ContentKey != "" {
		q := s.bind("SELECT id FROM books WHERE content_key = %s", 1)
		err := db.QueryRowContext(ctx, q, b.ContentKey).Scan(&id)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, fmt.Errorf("store: поиск книги по ключу: %w", err)
		}
	}
	if b.Filename != "" {
		q := s.bind("SELECT id FROM books WHERE path = %s AND filename = %s", 2)
		err := db.QueryRowContext(ctx, q, b.Path, b.Filename).Scan(&id)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, fmt.Errorf("store: поиск книги по пути: %w", err)
		}
	}
	return 0, nil
}

// prepareManualGenres помечает книги снимка с ручными жанрами и сносит их
// прежний набор жанров: выбор из копии заменяет его целиком.
func (s *DBStore) prepareManualGenres(ctx context.Context, q dbQuerier, books []SkeletonBook, bookIDs map[string]int64) error {
	seen := make(map[int64]bool)
	for _, b := range books {
		if !b.ManualGenres {
			continue
		}
		id, ok := bookIDs[bookRef(b.ContentKey, b.Path, b.Filename)]
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		if _, err := q.ExecContext(ctx, "UPDATE books SET genres_manual = 1 WHERE id = "+s.ph(1), id); err != nil {
			return fmt.Errorf("store: пометка ручных жанров: %w", err)
		}
		if _, err := q.ExecContext(ctx, "DELETE FROM book_genres WHERE book_id = "+s.ph(1), id); err != nil {
			return fmt.Errorf("store: очистка жанров книги: %w", err)
		}
	}
	return nil
}

// tableExists сообщает, есть ли таблица в этой базе. Нужна потому, что
// схема разных установок отличается: снимок может ссылаться на таблицу,
// которой здесь нет, и содержимое такой таблицы остаётся только в файле
// копии.
func (s *DBStore) tableExists(ctx context.Context, db dbQuerier, name string) bool {
	var q string
	if s.kind == config.DBPostgres {
		q = "SELECT 1 FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = " + s.ph(1)
	} else {
		q = "SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = " + s.ph(1)
	}
	var one int
	return db.QueryRowContext(ctx, q, name).Scan(&one) == nil
}

// allTables — все таблицы схемы eopds. Нужен только для тестов: снести
// базу целиком перед прогоном. Список дублирует baseline (0013) и правится
// вместе с ним.
var allTables = []string{
	"annotations_cache", "app_meta", "audit_log", "authors", "book_authors",
	"book_comments", "book_covers", "book_genres", "book_ratings", "book_series",
	"bookmarks", "books", "bookshelf", "branding", "catalogs", "counters",
	"dm_conversations", "dm_messages", "dm_notifications", "dm_participants",
	"downloads", "email_tokens", "genre_aliases", "genre_groups", "genres",
	"invites", "legacy_book_genres", "mail_sent", "mail_smtp",
	"registration_requests", "scan_files", "scan_runs", "schema_migrations",
	"series", "sessions", "settings", "system_events", "telegram_accounts",
	"user_subscriptions", "users", "whatsapp_accounts", "whatsapp_addresses",
}

// wipeAll сносит все таблицы схемы eopds (сама схема пересоздаётся
// миграциями). Используется тестами для чистой базы.
func (s *DBStore) wipeAll(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: wipe all: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if s.kind == config.DBSQLite {
		// Не отключаем foreign_keys (это состояние соединения из пула):
		// внутри общей транзакции откладываем проверку до коммита, когда
		// все зависимые таблицы уже удалены.
		if _, err := tx.ExecContext(ctx, "PRAGMA defer_foreign_keys = ON"); err != nil {
			return fmt.Errorf("store: defer foreign keys: %w", err)
		}
	}
	for _, t := range allTables {
		q := "DROP TABLE IF EXISTS " + t
		if s.kind == config.DBPostgres {
			q += " CASCADE"
		}
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("store: drop %s: %w", t, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: wipe all: commit: %w", err)
	}
	return nil
}

// wipeUserData сносит пользовательские данные перед заливкой снимка:
// содержимое таблиц копии, а также сессии и почтовые токены, которые на
// пользователей ссылаются. Библиотека не трогается.
func (s *DBStore) wipeUserData(ctx context.Context, q dbQuerier) error {
	// Внешние ключи остаются включёнными: порядок обратный порядку вставки,
	// поэтому зависимые таблицы удаляются раньше родительских.
	names := []string{"sessions", "email_tokens"}
	for i := len(userDataTables) - 1; i >= 0; i-- {
		names = append(names, userDataTables[i].name)
	}
	for _, t := range names {
		if !s.tableExists(ctx, q, t) {
			continue
		}
		if _, err := q.ExecContext(ctx, "DELETE FROM "+t); err != nil {
			return fmt.Errorf("store: очистка %s: %w", t, err)
		}
	}
	return nil
}

// insertSkeletons создаёт книги-скелеты и возвращает карту «ссылка → id».
func (s *DBStore) insertSkeletons(ctx context.Context, db dbQuerier, books []SkeletonBook) (map[string]int64, error) {
	ids := make(map[string]int64, len(books))
	if len(books) == 0 {
		return ids, nil
	}
	// Книги ссылаются на каталог: заводим один общий, содержимое каталогов
	// восстановится сканированием.
	q := s.bind("INSERT INTO catalogs (name, path, kind) VALUES (%s, %s, %s)", 3)
	res, err := db.ExecContext(ctx, q, "восстановлено", "/", 0)
	if err != nil {
		return nil, fmt.Errorf("store: restore catalog: %w", err)
	}
	catalogID, err := res.LastInsertId()
	if err != nil || catalogID == 0 {
		if err := db.QueryRowContext(ctx, "SELECT MAX(id) FROM catalogs").Scan(&catalogID); err != nil {
			return nil, fmt.Errorf("store: restore catalog id: %w", err)
		}
	}
	for _, b := range books {
		ref := bookRef(b.ContentKey, b.Path, b.Filename)
		manual := 0
		if b.ManualGenres {
			manual = 1
		}
		restricted := 0
		if b.Restricted {
			restricted = 1
		}
		// Ключ содержимого уникален: повтор в скелетах недопустим.
		if b.ContentKey != "" {
			var owner int64
			q := s.bind("SELECT id FROM books WHERE content_key = %s", 1)
			if err := db.QueryRowContext(ctx, q, b.ContentKey).Scan(&owner); err == nil {
				ids[ref] = owner
				continue
			} else if !errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("store: skeleton lookup: %w", err)
			}
		}
		addedAt := b.AddedAt
		if addedAt.IsZero() {
			addedAt = time.Now().UTC()
		}
		var id int64
		if s.kind == config.DBPostgres {
			q := s.bind(`INSERT INTO books (catalog_id, filename, path, format, size_bytes, content_key, genres_manual, restricted, added_at)
				VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s) RETURNING id`, 9)
			if err := db.QueryRowContext(ctx, q, catalogID, b.Filename, b.Path, b.Format, b.SizeBytes, b.ContentKey, manual, restricted, addedAt).Scan(&id); err != nil {
				return nil, fmt.Errorf("store: restore book %q: %w", b.Filename, err)
			}
		} else {
			q := s.bind(`INSERT INTO books (catalog_id, filename, path, format, size_bytes, content_key, genres_manual, restricted, added_at)
				VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s)`, 9)
			res, err := db.ExecContext(ctx, q, catalogID, b.Filename, b.Path, b.Format, b.SizeBytes, b.ContentKey, manual, restricted, addedAt.Format("2006-01-02 15:04:05"))
			if err != nil {
				return nil, fmt.Errorf("store: restore book %q: %w", b.Filename, err)
			}
			if id, err = res.LastInsertId(); err != nil {
				return nil, err
			}
		}
		ids[ref] = id
	}
	return ids, nil
}

// insertTable вставляет таблицу копии, подставляя book_id по ссылке.
func (s *DBStore) insertTable(ctx context.Context, db dbQuerier, t userDataTable, dt *DataTable, bookIDs map[string]int64) error {
	if len(dt.Rows) == 0 || len(dt.Columns) == 0 {
		return nil
	}
	// Таблицы нет в этой базе (снимок со старой или новой схемы) — писать
	// некуда, данные такой таблицы остаются только в файле копии.
	if !s.tableExists(ctx, db, t.name) {
		return nil
	}
	marks := make([]string, len(dt.Columns))
	cols := make([]string, len(dt.Columns))
	for i, c := range dt.Columns {
		marks[i] = s.ph(i + 1)
		cols[i] = c
		if c == "book_key" {
			// В снимке ссылка на книгу лежит в book_key, в таблице — book_id.
			cols[i] = "book_id"
		}
	}
	q := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", t.name, strings.Join(cols, ", "), strings.Join(marks, ", "))
	stmt, err := db.PrepareContext(ctx, q)
	if err != nil {
		return fmt.Errorf("store: prepare %s: %w", t.name, err)
	}
	defer stmt.Close()
	for _, row := range dt.Rows {
		if len(row) != len(dt.Columns) {
			return fmt.Errorf("store: %s: в строке %d значений, ожидалось %d", t.name, len(row), len(dt.Columns))
		}
		args := make([]any, len(row))
		skip := false
		for i, c := range dt.Columns {
			if c == "book_key" {
				ref, _ := row[i].(string)
				id, ok := bookIDs[ref]
				if !ok {
					// Книги нет в снимке: запись восстановить не к чему.
					skip = true
					break
				}
				args[i] = id
				continue
			}
			args[i] = importValue(row[i])
		}
		if skip {
			continue
		}
		if _, err := stmt.ExecContext(ctx, args...); err != nil {
			return fmt.Errorf("store: restore %s: %w", t.name, err)
		}
	}
	return nil
}

// insertManualGenres восстанавливает ручные жанры книг.
func (s *DBStore) insertManualGenres(ctx context.Context, db dbQuerier, refs []BookGenreRef, bookIDs map[string]int64) error {
	for _, r := range refs {
		bookID, ok := bookIDs[r.BookKey]
		if !ok || r.Genre == "" {
			continue
		}
		genreID, err := s.ensureGenre(ctx, db, r.Genre)
		if err != nil {
			return err
		}
		q := s.bind("INSERT INTO book_genres (book_id, genre_id) VALUES (%s, %s) ON CONFLICT DO NOTHING", 2)
		if _, err := db.ExecContext(ctx, q, bookID, genreID); err != nil {
			return fmt.Errorf("store: restore book genre: %w", err)
		}
	}
	return nil
}

// ensureGenre возвращает id жанра по коду, создавая его при отсутствии:
// сканирование подхватит жанр по коду и обновит его разделы.
func (s *DBStore) ensureGenre(ctx context.Context, db dbQuerier, code string) (int64, error) {
	q := s.bind("SELECT id FROM genres WHERE code = %s", 1)
	var id int64
	err := db.QueryRowContext(ctx, q, code).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("store: genre lookup: %w", err)
	}
	if s.kind == config.DBPostgres {
		q := s.bind("INSERT INTO genres (code, section, subsection) VALUES (%s, '', '') RETURNING id", 1)
		if err := db.QueryRowContext(ctx, q, code).Scan(&id); err != nil {
			return 0, fmt.Errorf("store: create genre %q: %w", code, err)
		}
		return id, nil
	}
	q = s.bind("INSERT INTO genres (code, section, subsection) VALUES (%s, '', '')", 1)
	res, err := db.ExecContext(ctx, q, code)
	if err != nil {
		return 0, fmt.Errorf("store: create genre %q: %w", code, err)
	}
	return res.LastInsertId()
}

// insertGenreAliases восстанавливает привязки групп жанров.
func (s *DBStore) insertGenreAliases(ctx context.Context, db dbQuerier, refs []GenreAliasRef) error {
	for _, r := range refs {
		if r.Alias == "" || r.Genre == "" {
			continue
		}
		id, err := s.ensureGenre(ctx, db, r.Genre)
		if err != nil {
			return err
		}
		q := s.bind("INSERT INTO genre_aliases (code, genre_id) VALUES (%s, %s) ON CONFLICT DO NOTHING", 2)
		if _, err := db.ExecContext(ctx, q, r.Alias, id); err != nil {
			return fmt.Errorf("store: restore genre alias: %w", err)
		}
	}
	return nil
}

// resetSequences сдвигает счётчики identity/serial за вставленные id:
// иначе первый же INSERT после восстановления упрётся в дубликат ключа.
func (s *DBStore) resetSequences(ctx context.Context, db dbQuerier) error {
	if s.kind != config.DBPostgres {
		return nil // SQLite сам поднимает AUTOINCREMENT до максимума
	}
	tables := append([]string{"books", "catalogs", "genres"}, tableNames()...)
	for _, t := range tables {
		var hasID int
		q := "SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = $1 AND column_name = 'id'"
		if err := db.QueryRowContext(ctx, q, t).Scan(&hasID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue // у таблицы нет столбца id
			}
			return fmt.Errorf("store: columns of %s: %w", t, err)
		}
		var seq sql.NullString
		if err := db.QueryRowContext(ctx, "SELECT pg_get_serial_sequence('public.'||$1, 'id')", t).Scan(&seq); err != nil {
			return fmt.Errorf("store: sequence of %s: %w", t, err)
		}
		if !seq.Valid || seq.String == "" {
			continue // у таблицы нет identity/serial столбца id
		}
		resetQ := fmt.Sprintf("SELECT setval($1, COALESCE((SELECT MAX(id) FROM public.%s), 0) + 1, false)", t)
		if _, err := db.ExecContext(ctx, resetQ, seq.String); err != nil {
			return fmt.Errorf("store: reset sequence %s: %w", t, err)
		}
	}
	return nil
}

// tableNames — имена пользовательских таблиц копии.
func tableNames() []string {
	out := make([]string, len(userDataTables))
	for i, t := range userDataTables {
		out[i] = t.name
	}
	return out
}

func findTable(tables []DataTable, name string) *DataTable {
	for i := range tables {
		if tables[i].Name == name {
			return &tables[i]
		}
	}
	return nil
}

// dumpValue приводит значение из БД к виду, пригодному для JSON.
func dumpValue(v any) any {
	switch val := v.(type) {
	case nil:
		return nil
	case []byte:
		// Бинарные колонки (логотип) помечаем отдельно: строка JSON
		// в base64 не отличима от обычного текста.
		return map[string]any{"b64": base64.StdEncoding.EncodeToString(val)}
	case time.Time:
		return val.UTC().Format(time.RFC3339Nano)
	case int64, float64, bool, string:
		return val
	default:
		return fmt.Sprintf("%v", val)
	}
}

// importValue возвращает значение снимка к типу, который примет драйвер.
func importValue(v any) any {
	switch val := v.(type) {
	case nil, bool, string:
		return val
	case json.Number:
		if i, err := val.Int64(); err == nil {
			return i
		}
		if f, err := val.Float64(); err == nil {
			return f
		}
		return val.String()
	case float64:
		if val == float64(int64(val)) {
			return int64(val)
		}
		return val
	case map[string]any:
		if b64, ok := val["b64"].(string); ok {
			if data, err := base64.StdEncoding.DecodeString(b64); err == nil {
				return data
			}
		}
		return nil
	default:
		return fmt.Sprintf("%v", val)
	}
}

// toInt64 вытаскивает целое из значения строки снимка.
func toInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case float64:
		return int64(n), true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case string:
		var i int64
		if _, err := fmt.Sscanf(n, "%d", &i); err == nil {
			return i, true
		}
	}
	return 0, false
}

// toTime разбирает отметку времени из БД (time.Time или строка).
func toTime(v any) (time.Time, bool) {
	switch t := v.(type) {
	case time.Time:
		return t.UTC(), true
	case string:
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05.999999999-07:00", "2006-01-02 15:04:05"} {
			if ts, err := time.Parse(layout, t); err == nil {
				return ts.UTC(), true
			}
		}
	}
	return time.Time{}, false
}
