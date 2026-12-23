package store

import (
	"context"
	"fmt"
	"strings"
)

// BackupBook — книга для резервной копии: запись books вместе со связями,
// достаточными, чтобы восстановить каталог без файлов библиотеки.
type BackupBook struct {
	ID          int64    `json:"-"`
	ContentKey  string   `json:"content_key"`
	Path        string   `json:"path"`
	Filename    string   `json:"filename"`
	Format      string   `json:"format"`
	Size        int64    `json:"size"`
	Title       string   `json:"title"`
	Annotation  string   `json:"annotation,omitempty"`
	Lang        string   `json:"lang,omitempty"`
	DocDate     string   `json:"doc_date,omitempty"`
	Restricted  bool     `json:"restricted,omitempty"`
	Authors     []string `json:"authors,omitempty"`
	Series      string   `json:"series,omitempty"`
	SeriesIndex int      `json:"series_index,omitempty"`
	Genres      []string `json:"genres,omitempty"`
}

// ListBackupBooks выбирает книги для резервной копии по возрастанию id.
// Берутся только книги с ключом содержимого: без ключа книгу нельзя
// сопоставить с библиотекой при восстановлении.
func (s *DBStore) ListBackupBooks(ctx context.Context, afterID int64, limit int) ([]BackupBook, error) {
	if limit <= 0 {
		limit = 200
	}
	q := s.bind("SELECT id, content_key, path, filename, format, size_bytes, title, "+
		"annotation, lang, docdate, restricted FROM books "+
		"WHERE content_key <> '' AND id > %s ORDER BY id LIMIT %s", 2)
	rows, err := s.db.QueryContext(ctx, q, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("store: list books for backup: %w", err)
	}
	var books []BackupBook
	for rows.Next() {
		var b BackupBook
		var restricted int
		if err := rows.Scan(&b.ID, &b.ContentKey, &b.Path, &b.Filename, &b.Format, &b.Size,
			&b.Title, &b.Annotation, &b.Lang, &b.DocDate, &restricted); err != nil {
			rows.Close()
			return nil, err
		}
		b.Restricted = restricted != 0
		books = append(books, b)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(books) == 0 {
		return nil, nil
	}
	if err := s.fillBackupLinks(ctx, books); err != nil {
		return nil, err
	}
	return books, nil
}

// fillBackupLinks подгружает авторов, серию и жанры для пачки книг.
func (s *DBStore) fillBackupLinks(ctx context.Context, books []BackupBook) error {
	index := make(map[int64]int, len(books))
	placeholders := make([]string, 0, len(books))
	args := make([]any, 0, len(books))
	for i := range books {
		index[books[i].ID] = i
		args = append(args, books[i].ID)
		placeholders = append(placeholders, s.ph(len(args)))
	}
	list := strings.Join(placeholders, ", ")

	// Авторы в порядке добавления.
	q := s.bind("SELECT ba.book_id, a.full_name FROM book_authors ba "+
		"JOIN authors a ON a.id = ba.author_id WHERE ba.book_id IN ("+list+") ORDER BY ba.book_id, a.full_name", len(args))
	if err := s.collectBackupNames(ctx, q, "authors", args, index, books); err != nil {
		return err
	}
	// Жанры: коды (стабильнее названий).
	q = s.bind("SELECT bg.book_id, g.code FROM book_genres bg "+
		"JOIN genres g ON g.id = bg.genre_id WHERE bg.book_id IN ("+list+") ORDER BY bg.book_id, g.code", len(args))
	if err := s.collectBackupNames(ctx, q, "genres", args, index, books); err != nil {
		return err
	}
	// Серия одна на книгу.
	q = s.bind("SELECT bs.book_id, se.title, bs.seq_no FROM book_series bs "+
		"JOIN series se ON se.id = bs.series_id WHERE bs.book_id IN ("+list+") ORDER BY bs.book_id", len(args))
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("store: backup series: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var title string
		var seq int
		if err := rows.Scan(&id, &title, &seq); err != nil {
			return err
		}
		if i, ok := index[id]; ok {
			books[i].Series, books[i].SeriesIndex = title, seq
		}
	}
	return rows.Err()
}

func (s *DBStore) collectBackupNames(ctx context.Context, q, field string, args []any, index map[int64]int, books []BackupBook) error {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("store: backup %s: %w", field, err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return err
		}
		i, ok := index[id]
		if !ok {
			continue
		}
		if field == "authors" {
			books[i].Authors = append(books[i].Authors, name)
		} else {
			books[i].Genres = append(books[i].Genres, name)
		}
	}
	return rows.Err()
}

// ContentKeyOwners возвращает ключи содержимого, которые уже есть в
// библиотеке (ключ -> id книги). Нужно восстановлению из копии: по нему
// видно, какие книги уже на месте.
func (s *DBStore) ContentKeyOwners(ctx context.Context) (map[string]int64, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, content_key FROM books WHERE content_key <> ''")
	if err != nil {
		return nil, fmt.Errorf("store: content key owners: %w", err)
	}
	defer rows.Close()
	owners := make(map[string]int64)
	for rows.Next() {
		var id int64
		var key string
		if err := rows.Scan(&id, &key); err != nil {
			return nil, err
		}
		owners[key] = id
	}
	return owners, rows.Err()
}
