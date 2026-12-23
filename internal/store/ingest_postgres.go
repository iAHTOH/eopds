package store

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"

	meta "github.com/iAHTOH/eopds/internal/media/metadata"
)

type importBookKey struct{ path, filename string }

// Keep the encoded text for one attempt bounded when a batch contains large
// annotations. The row importer handles those batches without copying all text.
const maxGroupAnnotationBytes = 32 << 20

// Duplicate keys, legacy renames and restriction-only records depend on the
// order in which the caller supplied them. Handle those with the row importer.
func (s *DBStore) postgresBatchKeys(books []IngestBook) map[importBookKey]int {
	if !s.dialectIsPG() || len(books) < 2 || len(books) > 1000 {
		return nil
	}
	keys := make(map[importBookKey]int, len(books))
	annotationBytes := 0
	for i, b := range books {
		key := importBookKey{b.importPath(), b.Filename}
		if _, exists := keys[key]; exists || b.LegacyFilename != "" || b.RestrictExistingOnly {
			return nil
		}
		annotationBytes += len(b.Annotation)
		if annotationBytes > maxGroupAnnotationBytes {
			return nil
		}
		keys[key] = i
	}
	return keys
}

// PostgreSQL returns actual updated and inserted rows separately. If a
// concurrent insert wins, the importer detects the missing result and retries
// the group with the row importer in the same transaction.
const mergePostgresImportBooks = `
WITH incoming AS MATERIALIZED (
	SELECT * FROM unnest(
		$1::bigint[], $2::text[], $3::text[], $4::text[], $5::bigint[], $6::text[],
		$7::text[], $8::text[], $9::text[], $10::text[], $11::smallint[], $12::smallint[], $13::boolean[], $14::boolean[], $15::boolean[], $16::boolean[],
		$17::text[]
	) AS i(catalog_id, filename, path, format, size_bytes, title, search_title,
		annotation, docdate, lang, lang_code, restricted, annotation_available, title_available, date_available, language_available, content_key)
),
updated AS (
	UPDATE books b SET catalog_id = i.catalog_id, format = i.format, size_bytes = i.size_bytes,
		title = CASE WHEN i.title_available THEN i.title ELSE b.title END,
		search_title = CASE WHEN i.title_available THEN i.search_title ELSE b.search_title END,
		annotation = CASE WHEN i.annotation_available THEN i.annotation ELSE b.annotation END,
		docdate = CASE WHEN i.date_available THEN i.docdate ELSE b.docdate END,
		lang = CASE WHEN i.language_available THEN i.lang ELSE b.lang END,
		lang_code = CASE WHEN i.title_available THEN i.lang_code ELSE b.lang_code END,
		restricted = COALESCE(i.restricted, b.restricted), updated_at = CURRENT_TIMESTAMP,
		-- Ключ содержимого ставим, только если он ещё не посчитан и свободен:
		-- занятый ключ означает дубликат или переезд (их разбирает построчный импорт).
		content_key = CASE WHEN b.content_key = '' AND i.content_key <> ''
			AND NOT EXISTS (SELECT 1 FROM books o WHERE o.content_key = i.content_key)
			THEN i.content_key ELSE b.content_key END
	FROM incoming i
	WHERE b.path = i.path AND b.filename = i.filename
	RETURNING b.id, b.path, b.filename, b.genres_manual
),
inserted AS (
	INSERT INTO books (catalog_id, filename, path, format, size_bytes, title, search_title,
		annotation, docdate, lang, lang_code, restricted, content_key)
	SELECT i.catalog_id, i.filename, i.path, i.format, i.size_bytes, i.title, i.search_title,
		i.annotation, i.docdate, i.lang, i.lang_code, COALESCE(i.restricted, 0), i.content_key
	FROM incoming i
	WHERE NOT EXISTS (SELECT 1 FROM updated u WHERE u.path = i.path AND u.filename = i.filename)
	-- DO NOTHING без цели: конфликт по content_key (дубликат или переезд)
	-- тоже должен молча пропустить строку, чтобы её разобрал построчный импорт.
	ON CONFLICT DO NOTHING
	RETURNING id, path, filename, genres_manual
)
SELECT id, path, filename, false, genres_manual FROM updated
UNION ALL
SELECT id, path, filename, true, genres_manual FROM inserted`

type postgresImportBook struct {
	id           int64
	created      bool
	manualGenres bool
	authors      []string
	series       string
}

func (s *DBStore) importPostgresBooks(ctx context.Context, tx *sql.Tx, cache *ingestCache, books []IngestBook, keys map[importBookKey]int, genreIDs map[string]int64) (BatchResult, error) {
	n := len(books)
	catalogs, sizes := make([]int64, n), make([]int64, n)
	paths, filenames, formats := make([]string, n), make([]string, n), make([]string, n)
	titles, searchTitles := make([]string, n), make([]string, n)
	docDates, languages := make([]string, n), make([]string, n)
	annotations, annotationAvailable := make([]string, n), make([]bool, n)
	contentKeys := make([]string, n)
	titleAvailable, dateAvailable, languageAvailable := make([]bool, n), make([]bool, n), make([]bool, n)
	langCodes, restrictions := make([]int16, n), make([]*int16, n)
	records := make([]postgresImportBook, n)
	catalogIDs := make(map[string]int64)

	for i, b := range books {
		path, title := b.importPath(), b.importTitle()
		catalogPath := b.importCatalogPath(path)
		catalog, ok := catalogIDs[catalogPath]
		if !ok {
			var err error
			catalog, err = s.ensureCatalogTreeCached(ctx, tx, cache, catalogPath, b.CatalogType)
			if err != nil {
				return BatchResult{}, err
			}
			catalogIDs[catalogPath] = catalog
		}
		catalogs[i], sizes[i] = catalog, b.Size
		paths[i], filenames[i], formats[i] = path, b.Filename, b.Format
		titles[i], searchTitles[i] = title, strings.ToLower(title)
		docDates[i], languages[i] = b.DocDate, b.Lang
		langCodes[i] = int16(langCodeOf(searchTitles[i]))
		annotations[i], annotationAvailable[i] = b.Annotation, !b.AnnotationUnavailable
		contentKeys[i] = b.ContentKey
		titleAvailable[i] = b.Missing&meta.MissingTitle == 0
		dateAvailable[i] = b.Missing&meta.MissingDocDate == 0
		languageAvailable[i] = b.Missing&meta.MissingLanguage == 0
		if b.RestrictionKnown || b.Restricted {
			flag := int16(restrictedFlag(b.Restricted))
			restrictions[i] = &flag
		}
		records[i].authors = collectImportNames(b.Authors, cache.authors)
		if name := truncateImportName(strings.TrimSpace(b.SeriesTitle)); name != "" {
			records[i].series = name
			cache.series[name] = 0
		}
	}

	rows, err := tx.QueryContext(ctx, mergePostgresImportBooks, catalogs, filenames, paths, formats,
		sizes, titles, searchTitles, annotations, docDates, languages, langCodes, restrictions, annotationAvailable, titleAvailable, dateAvailable, languageAvailable, contentKeys)
	if err != nil {
		return BatchResult{}, fmt.Errorf("store: merge books: %w", err)
	}
	res, err := readMergedPostgresBooks(rows, records, keys)
	if err != nil {
		return BatchResult{}, err
	}

	for _, dictionary := range []struct{ table, name, search string }{
		{"authors", "full_name", "search_full_name"},
		{"series", "title", "search_title"},
	} {
		names := cache.dictionary(dictionary.table)
		if err := s.resolvePostgresImportNames(ctx, tx, dictionary.table, dictionary.name, dictionary.search, names); err != nil {
			return BatchResult{}, err
		}
	}

	var authors, genres, series postgresImportLinks
	var seriesNumbers []int64
	for i, record := range records {
		b := books[i]
		authors.add(record, record.authors, cache.authors, b.Missing&meta.MissingAuthors == 0)
		if !record.manualGenres && (record.created || b.Missing&meta.MissingGenres == 0) {
			if !record.created {
				genres.replace = append(genres.replace, record.id)
			}
			for _, id := range classifyGenres(b.Genres, genreIDs) {
				genres.books = append(genres.books, record.id)
				genres.targets = append(genres.targets, id)
			}
		}
		if !record.created && b.Missing&meta.MissingSeries == 0 {
			series.replace = append(series.replace, record.id)
		}
		if record.series != "" {
			series.books = append(series.books, record.id)
			series.targets = append(series.targets, cache.series[record.series])
			seriesNumbers = append(seriesNumbers, int64(b.SeriesIndex))
		}
	}
	if err := authors.write(ctx, tx, "book_authors", "author_id", nil); err != nil {
		return BatchResult{}, err
	}
	if err := genres.write(ctx, tx, "book_genres", "genre_id", nil); err != nil {
		return BatchResult{}, err
	}
	if err := series.write(ctx, tx, "book_series", "series_id", seriesNumbers); err != nil {
		return BatchResult{}, err
	}
	if libraryID := s.libraryUserID.Load(); libraryID > 0 {
		for i, record := range records {
			b := books[i]
			if b.Missing&meta.MissingLibraryRating == 0 && (b.LibRate > 0 || !record.created) {
				if err := s.setLibraryRating(ctx, tx, libraryID, record.id, b.LibRate); err != nil {
					return BatchResult{}, err
				}
			}
		}
	}
	return res, nil
}

func readMergedPostgresBooks(rows *sql.Rows, records []postgresImportBook, keys map[importBookKey]int) (BatchResult, error) {
	defer rows.Close()
	var res BatchResult
	for rows.Next() {
		var key importBookKey
		var id int64
		var created bool
		var manualGenres int
		if err := rows.Scan(&id, &key.path, &key.filename, &created, &manualGenres); err != nil {
			return BatchResult{}, err
		}
		i, ok := keys[key]
		if !ok {
			return BatchResult{}, fmt.Errorf("store: unexpected book returned by group import")
		}
		records[i].id, records[i].created = id, created
		records[i].manualGenres = manualGenres != 0
		if created {
			res.Created++
		} else {
			res.Updated++
		}
	}
	if err := rows.Err(); err != nil {
		return BatchResult{}, err
	}
	if res.Created+res.Updated != int64(len(records)) {
		return BatchResult{}, fmt.Errorf("store: group import did not return every book")
	}
	return res, nil
}

func collectImportNames(names []string, ids map[string]int64) []string {
	var collected []string
	for _, name := range names {
		if name = truncateImportName(strings.TrimSpace(name)); name != "" {
			ids[name] = 0
			collected = append(collected, name)
		}
	}
	return collected
}

func (s *DBStore) resolvePostgresImportNames(ctx context.Context, tx *sql.Tx, table, column, search string, ids map[string]int64) error {
	var missing []string
	s.cacheMu.RLock()
	shared := s.dictCache(table)
	for name := range ids {
		if id, ok := shared[name]; ok {
			ids[name] = id
		} else {
			missing = append(missing, name)
		}
	}
	s.cacheMu.RUnlock()
	if len(missing) == 0 {
		return nil
	}
	sort.Strings(missing)
	columns, source, args := column, "unnest($1::text[])", []any{missing}
	if search != "" {
		columns += ", " + search
		source = "unnest($1::text[], $2::text[])"
		searchNames := make([]string, len(missing))
		for i, name := range missing {
			searchNames[i] = strings.ToLower(name)
		}
		args = append(args, searchNames)
	}
	// All SQL identifiers come from the fixed dictionary definitions above.
	insert := "INSERT INTO " + table + " (" + columns + ") SELECT * FROM " + source +
		" ON CONFLICT (" + column + ") DO NOTHING"
	if _, err := tx.ExecContext(ctx, insert, args...); err != nil {
		return fmt.Errorf("store: insert %s as a group: %w", table, err)
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+column+", id FROM "+table+" WHERE "+column+" = ANY($1::text[])", missing)
	if err != nil {
		return fmt.Errorf("store: find %s as a group: %w", table, err)
	}
	defer rows.Close()
	found := 0
	for rows.Next() {
		var name string
		var id int64
		if err := rows.Scan(&name, &id); err != nil {
			return err
		}
		ids[name] = id
		found++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if found != len(missing) {
		return fmt.Errorf("store: group import did not resolve every entry in %s", table)
	}
	return nil
}

type postgresImportLinks struct {
	books, targets, replace []int64
}

func (l *postgresImportLinks) add(record postgresImportBook, names []string, ids map[string]int64, replace bool) {
	if !record.created && replace {
		l.replace = append(l.replace, record.id)
	}
	for _, name := range names {
		l.books = append(l.books, record.id)
		l.targets = append(l.targets, ids[name])
	}
}

func (l postgresImportLinks) write(ctx context.Context, tx *sql.Tx, table, target string, numbers []int64) error {
	if len(l.replace) > 0 {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE book_id = ANY($1::bigint[])", l.replace); err != nil {
			return fmt.Errorf("store: replace %s as a group: %w", table, err)
		}
	}
	if len(l.books) == 0 {
		return nil
	}
	columns, source, args := "book_id, "+target, "unnest($1::bigint[], $2::bigint[])", []any{l.books, l.targets}
	if numbers != nil {
		columns += ", seq_no"
		source = "unnest($1::bigint[], $2::bigint[], $3::bigint[])"
		args = append(args, numbers)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO "+table+" ("+columns+") SELECT * FROM "+source+" ON CONFLICT DO NOTHING", args...); err != nil {
		return fmt.Errorf("store: link %s as a group: %w", table, err)
	}
	return nil
}
