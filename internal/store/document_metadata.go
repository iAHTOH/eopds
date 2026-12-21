package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"

	meta "github.com/iAHTOH/eopds/internal/media/metadata"
)

// Enrich documents whose metadata was unavailable during the scan. Reading
// a card must never recreate a deleted book or replace manually chosen genres.
func (s *DBStore) enrichDocumentMetadata(ctx context.Context, book *LibraryBook, data meta.BookData) error {
	s.genreMu.RLock()
	defer s.genreMu.RUnlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	q := s.bind(`SELECT b.title,b.filename,b.lang,b.docdate,b.genres_manual,
		EXISTS(SELECT 1 FROM book_authors WHERE book_id=b.id),
		EXISTS(SELECT 1 FROM book_series WHERE book_id=b.id),
		EXISTS(SELECT 1 FROM book_genres bg JOIN genres g ON g.id=bg.genre_id WHERE bg.book_id=b.id AND g.code<>'unknown')
		FROM books b WHERE b.id=%s AND b.path=%s AND b.filename=%s AND b.format=%s`, 4)
	if s.dialectIsPG() {
		q += " FOR UPDATE OF b"
	}
	var title, filename, lang, docDate string
	var manual int
	var hasAuthors, hasSeries, hasGenres bool
	if err := tx.QueryRowContext(ctx, q, book.ID, book.Path, book.Filename, book.Format).Scan(&title, &filename, &lang, &docDate, &manual, &hasAuthors, &hasSeries, &hasGenres); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	fallback := filepath.Base(filename)
	stem := strings.TrimSuffix(fallback, filepath.Ext(fallback))
	newTitle := truncateImportName(strings.TrimSpace(data.Title))
	var titleArg, searchArg, codeArg any
	if newTitle != "" && newTitle != title && (title == "" || title == truncateImportName(fallback) || title == truncateImportName(stem) || title == truncateImportName(filename)) {
		titleArg, searchArg, codeArg = newTitle, strings.ToLower(newTitle), langCodeOf(strings.ToLower(newTitle))
	}
	var langArg, dateArg any
	if lang == "" && data.Lang != "" {
		langArg = data.Lang
	}
	if docDate == "" && data.DocDate != "" {
		dateArg = data.DocDate
	}
	fieldsChanged := titleArg != nil || langArg != nil || dateArg != nil
	if fieldsChanged {
		q := s.bind(`UPDATE books SET title=COALESCE(%s,title), search_title=COALESCE(%s,search_title),
			lang_code=COALESCE(%s,lang_code), lang=COALESCE(%s,lang), docdate=COALESCE(%s,docdate)
			WHERE id=%s`, 6)
		if _, err := tx.ExecContext(ctx, q, titleArg, searchArg, codeArg, langArg, dateArg, book.ID); err != nil {
			return err
		}
	}
	const missingLinks = meta.MissingAuthors | meta.MissingGenres | meta.MissingSeries | meta.MissingLibraryRating
	links := IngestBook{Missing: missingLinks}
	if !hasAuthors && len(data.Authors) > 0 {
		links.Authors = data.Authors
		links.Missing &^= meta.MissingAuthors
	}
	if !hasSeries && data.Series != nil && strings.TrimSpace(data.Series.Title) != "" {
		links.SeriesTitle, links.SeriesIndex = data.Series.Title, data.Series.Index
		links.Missing &^= meta.MissingSeries
	}
	var genreIDs map[string]int64
	if manual == 0 && !hasGenres && len(data.Genres) > 0 {
		genreIDs, err = importGenreIDs(ctx, tx)
		if err != nil {
			return err
		}
		for _, id := range classifyGenres(data.Genres, genreIDs) {
			if id != genreIDs[UnknownGenreCode] {
				links.Genres = data.Genres
				links.Missing &^= meta.MissingGenres
				break
			}
		}
	}
	linksChanged := links.Missing != missingLinks
	if linksChanged {
		if err := s.updateBookLinks(ctx, tx, newIngestCache(), book.ID, links, false, manual != 0, genreIDs); err != nil {
			return err
		}
	}
	updated := *book
	if err := s.saveAnnotation(ctx, tx, &updated, data); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if fieldsChanged || linksChanged {
		s.invalidateBookCards()
		s.prefixCounts.clear()
		s.rootPrefixes.clear()
		fresh, err := s.GetBook(ctx, book.ID)
		if err != nil {
			return err
		}
		updated = fresh
	}
	*book = updated
	return nil
}
