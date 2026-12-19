package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	meta "github.com/iAHTOH/eopds/internal/media/metadata"
)

// BatchResult — агрегированный итог пакетного импорта.
type BatchResult struct {
	Created             int64
	Updated             int64
	Errors              int64
	Failures            []BookImportFailure
	RestrictionsUpdated int64
}

// BookImportFailure identifies a book that was rolled back within a committed batch.
type BookImportFailure struct {
	Index int
	Err   error
}

// ingestCache — кэши справочников в пределах одной транзакции-пачки.
// Позволяет не делать повторные SELECT для уже виденных авторов/серий/
// жанров/каталогов (в коллекции тысячи повторов).
type ingestCache struct {
	authors  map[string]int64 // full_name -> id
	series   map[string]int64 // title -> id
	genres   map[string]int64 // code -> id
	catalogs map[string]int64 // path -> id

}

func newIngestCache() *ingestCache {
	return &ingestCache{
		authors:  make(map[string]int64),
		series:   make(map[string]int64),
		genres:   make(map[string]int64),
		catalogs: make(map[string]int64),
	}
}

// ImportBooks импортирует пачку книг в ОДНОЙ транзакции.
//
// Зачем: при первичном сканировании больших коллекций (тысячи книг) одна
// транзакция на книгу даёт лишний round-trip на BEGIN/COMMIT. Здесь все книги
// пачки пишутся одной транзакцией. PostgreSQL сначала пробует групповые
// операции, а при ошибке повторяет пачку с SAVEPOINT на каждую книгу.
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
	needLibrary, hasRating := false, false
	for _, b := range books {
		if b.Missing&meta.MissingLibraryRating == 0 && !b.RestrictExistingOnly {
			hasRating = true
			if b.LibRate > 0 {
				needLibrary = true
				break
			}
		}
	}
	if needLibrary {
		if _, err := s.EnsureLibraryUser(ctx); err != nil {
			return res, err
		}
	} else if hasRating {
		s.libraryUserIDOrZero(ctx)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return res, fmt.Errorf("store: import batch tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	cache := newIngestCache()
	grouped := false
	if keys := s.postgresBatchKeys(books); keys != nil {
		if _, err := tx.ExecContext(ctx, "SAVEPOINT import_group"); err != nil {
			return BatchResult{}, fmt.Errorf("store: savepoint import group: %w", err)
		}
		res, err = s.importPostgresBooks(ctx, tx, cache, books, keys)
		grouped = err == nil
		if !grouped {
			if ctx.Err() != nil {
				return BatchResult{}, ctx.Err()
			}
			if _, rollbackErr := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT import_group"); rollbackErr != nil {
				return BatchResult{}, fmt.Errorf("store: rollback import group after %v: %w", err, rollbackErr)
			}
			cache = newIngestCache()
		}
		if _, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT import_group"); err != nil {
			return BatchResult{}, fmt.Errorf("store: release import group: %w", err)
		}
	}
	if !grouped {
		res, err = s.importBooksIndividually(ctx, tx, cache, books)
		if err != nil {
			return BatchResult{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return BatchResult{}, fmt.Errorf("store: commit batch: %w", err)
	}
	s.publishIngestCache(cache)
	return res, nil
}

func (s *DBStore) importBooksIndividually(ctx context.Context, tx *sql.Tx, cache *ingestCache, books []IngestBook) (BatchResult, error) {
	var res BatchResult
	for i, b := range books {
		if err := ctx.Err(); err != nil {
			return BatchResult{}, err
		}
		if _, err := tx.ExecContext(ctx, "SAVEPOINT import_book"); err != nil {
			return BatchResult{}, fmt.Errorf("store: savepoint: %w", err)
		}
		created, err := s.importBookCore(ctx, tx, cache, b)
		switch {
		case err == errBookNotImported:
			// A restriction-only entry has no matching book.
		case err != nil:
			if _, rollbackErr := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT import_book"); rollbackErr != nil {
				return BatchResult{}, fmt.Errorf("store: rollback book after %v: %w", err, rollbackErr)
			}
			// IDs allocated since this savepoint may no longer exist. Previously
			// committed IDs stay in the shared cache.
			*cache = *newIngestCache()
			res.Errors++
			res.Failures = append(res.Failures, BookImportFailure{Index: i, Err: err})
		case created:
			res.Created++
		default:
			res.Updated++
			if b.RestrictExistingOnly {
				res.RestrictionsUpdated++
			}
		}
		if _, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT import_book"); err != nil {
			return BatchResult{}, fmt.Errorf("store: release savepoint: %w", err)
		}
	}

	return res, nil
}

func (s *DBStore) publishIngestCache(cache *ingestCache) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	for _, kind := range []string{"authors", "genres", "series", "catalogs"} {
		dst := s.dictCache(kind)
		for name, id := range cache.dictionary(kind) {
			dst[name] = id
		}
	}
}

func (c *ingestCache) dictionary(kind string) map[string]int64 {
	switch kind {
	case "authors":
		return c.authors
	case "genres":
		return c.genres
	case "series":
		return c.series
	default:
		return c.catalogs
	}
}

// importBookCore — тело вставки одной книги в уже открытой транзакции.
// Возвращает created=true, если книга добавлена (а не обновлена).
func (s *DBStore) importBookCore(ctx context.Context, tx *sql.Tx, cache *ingestCache, b IngestBook) (bool, error) {
	path := b.importPath()
	if b.RestrictExistingOnly {
		legacy := b.LegacyFilename
		if legacy == "" {
			legacy = b.Filename
		}
		q := s.bind("UPDATE books SET restricted = 1, updated_at = CURRENT_TIMESTAMP "+
			"WHERE path = %s AND filename IN (%s, %s) AND restricted = 0", 3)
		res, err := tx.ExecContext(ctx, q, path, b.Filename, legacy)
		if err != nil {
			return false, err
		}
		if n, err := res.RowsAffected(); err != nil {
			return false, err
		} else if n == 0 {
			return false, errBookNotImported
		}
		return false, nil
	}
	title := b.importTitle()
	searchTitle := strings.ToLower(title)
	catalogID, err := s.ensureCatalogTreeCached(ctx, tx, cache, b.importCatalogPath(path), b.CatalogType)
	if err != nil {
		return false, err
	}

	// UPSERT книги по (path, filename).
	bookID, created, err := s.upsertBook(ctx, tx, catalogID, b, path, title, searchTitle)
	if err != nil {
		return false, err
	}

	if !created {
		for _, relation := range []struct {
			table string
			field meta.MissingFields
		}{
			{"book_authors", meta.MissingAuthors},
			{"book_genres", meta.MissingGenres},
			{"book_series", meta.MissingSeries},
		} {
			if b.Missing&relation.field != 0 {
				continue
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+relation.table+" WHERE book_id = "+s.ph(1), bookID); err != nil {
				return false, fmt.Errorf("store: replace %s: %w", relation.table, err)
			}
		}
	}

	// Авторы (кэш full_name -> id). Сами авторы создаются по одному (нужен id),
	// а связи пишутся одним запросом на книгу.
	authorLinks := make([]any, 0, 8)
	for _, name := range b.Authors {
		name = truncateImportName(strings.TrimSpace(name))
		if name == "" {
			continue
		}
		authorID, err := s.selectOrInsertCached(ctx, tx, cache, "authors", name,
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
	if st := truncateImportName(strings.TrimSpace(b.SeriesTitle)); st != "" {
		seriesID, err := s.selectOrInsertCached(ctx, tx, cache, "series", st,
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
		code = truncateImportName(strings.TrimSpace(code))
		if code == "" {
			continue
		}
		genreID, err := s.selectOrInsertCached(ctx, tx, cache, "genres", code,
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
	if b.Missing&meta.MissingLibraryRating == 0 && (b.LibRate > 0 || !created) {
		if id := s.libraryUserID.Load(); id > 0 {
			if err := s.setLibraryRating(ctx, tx, id, bookID, b.LibRate); err != nil {
				return false, err
			}
		}
	}

	return created, nil
}

func (b IngestBook) importPath() string {
	if b.BookPath != "" {
		return b.BookPath
	}
	return b.RelPath
}

func (b IngestBook) importTitle() string {
	title := truncateImportName(strings.TrimSpace(b.Title))
	if title == "" {
		return truncateImportName(b.Filename)
	}
	return title
}

// Для ZIP используется папка архива, для обычной книги — её каталог.
func (b IngestBook) importCatalogPath(path string) string {
	if !strings.HasSuffix(strings.ToLower(path), ".zip") {
		return path
	}
	if i := strings.LastIndex(path, "/"); i > 0 {
		return path[:i]
	}
	return b.RelPath
}

// truncateImportName limits indexed metadata without cutting a UTF-8 character.
func truncateImportName(value string) string {
	const maxCharacters = 254
	count := 0
	for i := range value {
		if count == maxCharacters {
			return value[:i]
		}
		count++
	}
	return value
}

// selectOrInsertCached — как selectOrInsert, но с кэшем id по ключу в пачке.
func (s *DBStore) selectOrInsertCached(ctx context.Context, tx *sql.Tx, cache *ingestCache, kind string, key, insQ, selQ string, keyArg any, insArgs ...any) (int64, error) {
	local := cache.dictionary(kind)
	if id, ok := local[key]; ok {
		return id, nil
	}
	s.cacheMu.RLock()
	id, ok := s.dictCache(kind)[key]
	s.cacheMu.RUnlock()
	if ok {
		return id, nil
	}
	id, err := s.selectOrInsert(ctx, tx, insQ, selQ, keyArg, insArgs...)
	if err != nil {
		return 0, err
	}
	local[key] = id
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
		cache.catalogs[acc] = id
		parentID = id
		lastID = id
	}
	return lastID, nil
}

// verifyBatchIntegrity проверяет связи старых каталогов, импортированных без FK.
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
