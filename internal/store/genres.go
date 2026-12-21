package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

const UnknownGenreCode = "unknown"

var ErrGenreConflict = errors.New("store: genre code is already registered")

type GenreGroup struct {
	Code, TitleRU, TitleEN string
	Genres                 []Genre
}

func (g GenreGroup) Name(lang string) string {
	return localizedGenreName(lang, g.TitleRU, g.TitleEN, g.Code)
}

type Genre struct {
	ID                     int64
	Code, TitleRU, TitleEN string
	Group                  string
	Count                  int64
}

func (g Genre) Name(lang string) string {
	return localizedGenreName(lang, g.TitleRU, g.TitleEN, g.Code)
}

func localizedGenreName(lang, titleRU, titleEN, code string) string {
	if lang == "ru" && titleRU != "" {
		return titleRU
	}
	if titleEN != "" {
		return titleEN
	}
	if titleRU != "" {
		return titleRU
	}
	return code
}

// GenreCatalogue groups the dictionary by its primary FB2 sections. The
// public view only includes genres assigned to books.
func (s *DBStore) GenreCatalogue(ctx context.Context, includeEmpty bool) ([]GenreGroup, error) {
	count, join := "0", "LEFT JOIN"
	if !includeEmpty {
		count = "(SELECT COUNT(*) FROM book_genres bg WHERE bg.genre_id = g.id)"
		join = "JOIN"
	}
	q := `SELECT gg.code, gg.title_ru, gg.title_en, COALESCE(g.id, 0), COALESCE(g.code, ''),
		COALESCE(g.subsection, ''), COALESCE(g.title_en, ''), ` + count +
		` FROM genre_groups gg ` + join + ` genres g ON g.section = gg.code`
	if !includeEmpty {
		q += ` WHERE EXISTS (SELECT 1 FROM book_genres bg WHERE bg.genre_id = g.id)`
	}
	q += ` ORDER BY CASE WHEN gg.code = 'unknown' THEN 1 ELSE 0 END, gg.code, g.code`
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var groups []GenreGroup
	for rows.Next() {
		var group GenreGroup
		var g Genre
		if err := rows.Scan(&group.Code, &group.TitleRU, &group.TitleEN, &g.ID, &g.Code, &g.TitleRU, &g.TitleEN, &g.Count); err != nil {
			return nil, err
		}
		if len(groups) == 0 || groups[len(groups)-1].Code != group.Code {
			groups = append(groups, group)
		}
		if g.ID != 0 {
			g.Group = group.Code
			last := &groups[len(groups)-1]
			last.Genres = append(last.Genres, g)
		}
	}
	return groups, rows.Err()
}

func normalizeGenreCode(code string) string { return strings.ToLower(strings.TrimSpace(code)) }

// importGenreIDs is shared by the per-book and PostgreSQL batch importers.
// The small dictionary is loaded once per transaction, including aliases.
func importGenreIDs(ctx context.Context, tx *sql.Tx) (map[string]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT code, id FROM genres UNION ALL SELECT code, genre_id FROM genre_aliases`)
	if err != nil {
		return nil, fmt.Errorf("store: load genre dictionary: %w", err)
	}
	defer rows.Close()
	ids := make(map[string]int64)
	for rows.Next() {
		var code string
		var id int64
		if err := rows.Scan(&code, &id); err != nil {
			return nil, err
		}
		ids[code] = id
	}
	return ids, rows.Err()
}

func classifyGenres(codes []string, ids map[string]int64) []int64 {
	var result []int64
	unknown := ids[UnknownGenreCode]
	for _, code := range codes {
		if id := ids[normalizeGenreCode(code)]; id != 0 && id != unknown {
			result = append(result, id)
		}
	}
	if len(result) == 0 {
		return []int64{unknown}
	}
	return result // The relation's primary key discards duplicate IDs.
}

// SaveGenre edits the label and group without changing the stable FB2 code.
// A new code also restores any matches retained from the old catalogue.
func (s *DBStore) SaveGenre(ctx context.Context, g Genre) error {
	s.genreMu.Lock()
	defer s.genreMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id int64
	if g.ID == 0 {
		q := s.bind(`INSERT INTO genres (code, section, subsection, title_en)
			SELECT %s, gg.code, %s, %s FROM genre_groups gg WHERE gg.code = %s AND gg.code <> 'unknown'
			AND NOT EXISTS (SELECT 1 FROM genre_aliases WHERE code = %s)
			ON CONFLICT DO NOTHING RETURNING id`, 5)
		err = tx.QueryRowContext(ctx, q, g.Code, g.TitleRU, g.TitleEN, g.Group, g.Code).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrGenreConflict
		}
		if err == nil {
			err = s.restoreLegacyGenre(ctx, tx, g.Code, id)
		}
	} else {
		q := s.bind(`UPDATE genres SET section = %s, subsection = %s, title_en = %s
			WHERE id = %s AND code <> 'unknown'
			AND EXISTS (SELECT 1 FROM genre_groups WHERE code = %s AND code <> 'unknown') RETURNING id`, 5)
		err = tx.QueryRowContext(ctx, q, g.Group, g.TitleRU, g.TitleEN, g.ID, g.Group).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.invalidateBookCards()
	return nil
}

// AddGenreAlias registers an alternative input code and classifies existing
// books that retained that unrecognised code from a previous installation.
func (s *DBStore) AddGenreAlias(ctx context.Context, code string, id int64) error {
	s.genreMu.Lock()
	defer s.genreMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	q := s.bind(`INSERT INTO genre_aliases (code, genre_id)
		SELECT %s, id FROM genres WHERE id = %s AND code <> 'unknown'
		AND NOT EXISTS (SELECT 1 FROM genres WHERE code = %s)
		ON CONFLICT DO NOTHING RETURNING genre_id`, 3)
	if err := tx.QueryRowContext(ctx, q, code, id, code).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrGenreConflict
		}
		return err
	}
	if err := s.restoreLegacyGenre(ctx, tx, code, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.invalidateBookCards()
	return nil
}

func (s *DBStore) restoreLegacyGenre(ctx context.Context, tx *sql.Tx, code string, id int64) error {
	add := s.bind(`INSERT INTO book_genres (book_id, genre_id)
		SELECT l.book_id, %s FROM legacy_book_genres l JOIN books b ON b.id = l.book_id
		WHERE l.code = %s AND b.genres_manual = 0 ON CONFLICT DO NOTHING`, 2)
	if _, err := tx.ExecContext(ctx, add, id, code); err != nil {
		return err
	}
	removeFallback := s.bind(`DELETE FROM book_genres WHERE genre_id = (SELECT id FROM genres WHERE code = 'unknown')
		AND book_id IN (SELECT l.book_id FROM legacy_book_genres l JOIN books b ON b.id = l.book_id
		    WHERE l.code = %s AND b.genres_manual = 0)`, 1)
	if _, err := tx.ExecContext(ctx, removeFallback, code); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM legacy_book_genres WHERE code = "+s.ph(1), code)
	return err
}

// SetBookGenres replaces the entire selection. A manual selection survives
// later imports of the same book, including a full scan.
func (s *DBStore) SetBookGenres(ctx context.Context, bookID int64, ids []int64) error {
	s.genreMu.Lock()
	defer s.genreMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, "UPDATE books SET genres_manual = 1 WHERE id = "+s.ph(1)+" RETURNING id", bookID).Scan(&bookID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM book_genres WHERE book_id = "+s.ph(1), bookID); err != nil {
		return err
	}
	var unknown int64
	if err := tx.QueryRowContext(ctx, "SELECT id FROM genres WHERE code = 'unknown'").Scan(&unknown); err != nil {
		return err
	}
	args := make([]any, 0, len(ids)*2)
	for _, id := range ids {
		if id != unknown {
			args = append(args, bookID, id)
		}
	}
	if len(args) == 0 {
		args = append(args, bookID, unknown)
	}
	if err := s.linkMany(ctx, tx, "INSERT INTO book_genres (book_id, genre_id)", 2, args); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.invalidateBookCards()
	return nil
}
