package store

import (
	"archive/zip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/iAHTOH/eopds/internal/media/bookformat"
	"github.com/iAHTOH/eopds/internal/platform/config"
)

// BookSource — поток с содержимым файла книги для отдачи клиенту.
// Reader нужно закрыть после использования (закрывает и ZIP-архив).
type BookSource struct {
	Reader      io.ReadCloser
	Filename    string
	ContentType string
	Size        int64 // -1, если неизвестно (например, элемент ZIP)
}

// BookFile открывает файл книги по id для скачивания: обычный файл на диске
// или элемент внутри ZIP-архива (контейнер определяется по пути).
func (s *DBStore) BookFile(ctx context.Context, id int64) (BookSource, error) {
	var path, filename, format string
	err := s.db.QueryRowContext(ctx,
		"SELECT path, filename, format FROM books WHERE id="+s.ph(1), id).
		Scan(&path, &filename, &format)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return BookSource{}, ErrNotFound
		}
		return BookSource{}, err
	}
	return s.openBookSource(path, filename, format)
}

func (s *DBStore) openBookSource(path, filename, format string) (BookSource, error) {
	ctype := contentTypeByFormat(format)
	// Контейнер: для ZIP — путь к самому архиву; иначе — путь к каталогу,
	// где лежит файл (path) + filename.
	zipPath := s.diskBookPath(path)

	// Книга внутри ZIP: path оканчивается на .zip.
	if strings.HasSuffix(strings.ToLower(path), ".zip") {
		zr, err := zip.OpenReader(zipPath)
		if err != nil {
			return BookSource{}, fmt.Errorf("store: book file: open zip: %w", err)
		}
		if f := findZipBook(zr.File, filename); f != nil {
			rc, err := f.Open()
			if err != nil {
				_ = zr.Close()
				return BookSource{}, fmt.Errorf("store: book file: zip entry: %w", err)
			}
			return BookSource{
				Reader:      &zipEntryReader{rc: rc, zr: zr},
				Filename:    filepath.Base(filename),
				ContentType: ctype,
				Size:        int64(f.UncompressedSize64),
			}, nil
		}
		_ = zr.Close()
		return BookSource{}, ErrNotFound
	}

	// Обычный файл: <root>/<path>/<filename>.
	full := filepath.Join(zipPath, filepath.FromSlash(filename))
	f, err := os.Open(full)
	if err != nil {
		if os.IsNotExist(err) {
			return BookSource{}, ErrNotFound
		}
		return BookSource{}, fmt.Errorf("store: book file: open: %w", err)
	}
	src := BookSource{Reader: f, Filename: filename, ContentType: ctype, Size: -1}
	if fi, err := f.Stat(); err == nil {
		src.Size = fi.Size()
	}
	return src, nil
}

// diskBookPath resolves paths outside the legacy library base. Only paths
// produced by the multi-root scanner carry the explicit double-slash prefix.
func (s *DBStore) diskBookPath(path string) string {
	if strings.HasPrefix(path, "//") {
		return filepath.FromSlash(path[2:])
	}
	return filepath.Join(s.libRoot, filepath.FromSlash(path))
}

// findZipBook prefers the full path, accepting a legacy basename only when
// it identifies a single entry.
func findZipBook(files []*zip.File, filename string) *zip.File {
	var fallback *zip.File
	ambiguous := false
	for _, f := range files {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.Name == filename {
			return f
		}
		name := f.Name
		if !strings.Contains(filename, "/") {
			name = filepath.Base(name)
		}
		if strings.EqualFold(name, filename) {
			ambiguous = ambiguous || fallback != nil
			fallback = f
		}
	}
	if ambiguous {
		return nil
	}
	return fallback
}

// zipEntryReader закрывает и элемент, и сам архив.
type zipEntryReader struct {
	rc io.ReadCloser
	zr *zip.ReadCloser
}

func (r *zipEntryReader) Read(p []byte) (int, error) { return r.rc.Read(p) }
func (r *zipEntryReader) Close() error {
	err := r.rc.Close()
	_ = r.zr.Close()
	return err
}

func contentTypeByFormat(format string) string {
	return bookformat.MIME(format)
}

// AddToShelf добавляет книгу на книжную полку пользователя (upsert) и обновляет
// время последнего обращения. Используется при скачивании книги.
func (s *DBStore) AddToShelf(ctx context.Context, userID, bookID int64) error {
	q := s.bind("INSERT INTO bookshelf (user_id, book_id, added_at, last_read_at) "+
		"VALUES (%s, %s, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP) "+
		"ON CONFLICT (user_id, book_id) DO UPDATE SET last_read_at = CURRENT_TIMESTAMP", 2)
	if _, err := s.db.ExecContext(ctx, q, userID, bookID); err != nil {
		return fmt.Errorf("store: add to shelf: %w", err)
	}
	return nil
}

// SaveReadingProgress сохраняет позицию чтения книги в онлайн-читалке
// (в bookmarks.position) и обновляет время обращения на полке.
// Позиция — произвольная строка, для читалки используется "percent:12.5".
func (s *DBStore) SaveReadingProgress(ctx context.Context, userID, bookID int64, position string) error {
	// На каждую книгу держим одну «якорную» закладку прогресса.
	var bmID int64
	err := s.db.QueryRowContext(ctx,
		s.bind("SELECT id FROM bookmarks WHERE user_id=%s AND book_id=%s AND (note IS NULL OR note='') ORDER BY id LIMIT 1", 2),
		userID, bookID).Scan(&bmID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("store: reading progress lookup: %w", err)
	}
	if errors.Is(err, sql.ErrNoRows) {
		q := s.bind("INSERT INTO bookmarks (user_id, book_id, position) VALUES (%s, %s, %s)", 3)
		if _, err := s.db.ExecContext(ctx, q, userID, bookID, position); err != nil {
			return fmt.Errorf("store: reading progress insert: %w", err)
		}
	} else {
		q := s.bind("UPDATE bookmarks SET position=%s WHERE id=%s", 2)
		if _, err := s.db.ExecContext(ctx, q, position, bmID); err != nil {
			return fmt.Errorf("store: reading progress update: %w", err)
		}
	}
	return s.AddToShelf(ctx, userID, bookID)
}

// ReadingProgress возвращает сохранённую позицию чтения (bookmarks.position).
// Если прогресса нет — пустая строка и nil.
func (s *DBStore) ReadingProgress(ctx context.Context, userID, bookID int64) (string, error) {
	var pos string
	err := s.db.QueryRowContext(ctx,
		s.bind("SELECT position FROM bookmarks WHERE user_id=%s AND book_id=%s AND (note IS NULL OR note='') ORDER BY id LIMIT 1", 2),
		userID, bookID).Scan(&pos)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", fmt.Errorf("store: reading progress: %w", err)
	}
	return pos, nil
}

// ShelfBooks возвращает книги на полке пользователя, последние добавленные
// сверху (по added_at DESC, при равенстве — по book_id DESC), постранично.
// ShelfPreview loads the three titles needed by the footer without counting
// the whole shelf or reading unused book relations.
func (s *DBStore) ShelfPreview(ctx context.Context, userID int64) ([]LibraryBook, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT b.id, b.title FROM bookshelf s JOIN books b ON b.id = s.book_id WHERE s.user_id="+s.ph(1)+" ORDER BY s.added_at DESC, b.id DESC LIMIT 3", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var books []LibraryBook
	for rows.Next() {
		var book LibraryBook
		if err := rows.Scan(&book.ID, &book.Title); err != nil {
			return nil, err
		}
		books = append(books, book)
	}
	return books, rows.Err()
}

func (s *DBStore) ShelfBooks(ctx context.Context, userID int64, page, size int) (LibraryPage, error) {
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 50
	}
	if size > 500 {
		size = 500
	}
	var total int64
	if err := s.db.QueryRowContext(ctx,
		s.bind("SELECT COUNT(*) FROM bookshelf WHERE user_id=%s", 1), userID).Scan(&total); err != nil {
		return LibraryPage{}, fmt.Errorf("store: shelf count: %w", err)
	}

	offset := (page - 1) * size
	q := "SELECT " + bookCols + " " +
		"FROM bookshelf s JOIN books b ON b.id = s.book_id WHERE s.user_id=" + s.ph(1) +
		" ORDER BY s.added_at DESC, b.id DESC" +
		" LIMIT " + s.ph(2) + " OFFSET " + s.ph(3)
	rows, err := s.db.QueryContext(ctx, q, userID, size, offset)
	if err != nil {
		return LibraryPage{}, fmt.Errorf("store: shelf books: %w", err)
	}
	items, err := s.readBookList(ctx, rows)
	if err != nil {
		return LibraryPage{}, err
	}

	pages := int((total + int64(size) - 1) / int64(size))
	return LibraryPage{Items: items, Total: total, Page: page, Size: size, Pages: pages}, nil
}

// RemoveFromShelf убирает книгу с полки пользователя (идемпотентно).
func (s *DBStore) RemoveFromShelf(ctx context.Context, userID, bookID int64) error {
	q := s.bind("DELETE FROM bookshelf WHERE user_id=%s AND book_id=%s", 2)
	if _, err := s.db.ExecContext(ctx, q, userID, bookID); err != nil {
		return fmt.Errorf("store: remove from shelf: %w", err)
	}
	return nil
}

func (s *DBStore) CountShelf(ctx context.Context, userID int64) (int64, error) {
	var total int64
	if err := s.db.QueryRowContext(ctx,
		s.bind("SELECT COUNT(*) FROM bookshelf WHERE user_id=%s", 1), userID).Scan(&total); err != nil {
		return 0, fmt.Errorf("store: count shelf: %w", err)
	}
	return total, nil
}

// UserBookState — состояние книги для конкретного пользователя в списках.
type UserBookState struct {
	OnShelf      bool
	ReadPercent  float64
	ReadPosition string
}

// parsePercentPosition разбирает позицию вида "percent:12.5".
func parsePercentPosition(pos string) float64 {
	pos = strings.TrimSpace(pos)
	if !strings.HasPrefix(pos, "percent:") {
		return 0
	}
	v, err := strconv.ParseFloat(strings.TrimPrefix(pos, "percent:"), 64)
	if err != nil || v < 0 || v > 100 {
		return 0
	}
	return v
}

// UserBookStates одним пакетом возвращает для пользователя отметку «на полке»
// и сохранённый прогресс чтения по переданным книгам.
func (s *DBStore) UserBookStates(ctx context.Context, userID int64, bookIDs []int64) (map[int64]UserBookState, error) {
	out := make(map[int64]UserBookState, len(bookIDs))
	if userID <= 0 || len(bookIDs) == 0 {
		return out, nil
	}
	uniq := make([]int64, 0, len(bookIDs))
	seen := make(map[int64]bool, len(bookIDs))
	for _, id := range bookIDs {
		if id > 0 && !seen[id] {
			seen[id] = true
			uniq = append(uniq, id)
		}
	}
	if len(uniq) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(uniq)+1)
	args = append(args, userID)
	for _, id := range uniq {
		args = append(args, id)
	}
	in := make([]string, len(uniq))
	for i := range uniq {
		in[i] = s.ph(i + 2)
	}
	placeholders := strings.Join(in, ", ")

	rows, err := s.db.QueryContext(ctx,
		"SELECT book_id FROM bookshelf WHERE user_id="+s.ph(1)+" AND book_id IN ("+placeholders+")", args...)
	if err != nil {
		return nil, fmt.Errorf("store: user shelf states: %w", err)
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		st := out[id]
		st.OnShelf = true
		out[id] = st
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	rows, err = s.db.QueryContext(ctx,
		"SELECT book_id, position FROM bookmarks WHERE user_id="+s.ph(1)+" AND (note IS NULL OR note='') AND book_id IN ("+placeholders+") ORDER BY id", args...)
	if err != nil {
		return nil, fmt.Errorf("store: user progress states: %w", err)
	}
	defer rows.Close()
	seenPos := make(map[int64]bool, len(uniq))
	for rows.Next() {
		var id int64
		var pos string
		if err := rows.Scan(&id, &pos); err != nil {
			return nil, err
		}
		if seenPos[id] {
			continue
		}
		seenPos[id] = true
		st := out[id]
		st.ReadPosition = pos
		st.ReadPercent = parsePercentPosition(pos)
		out[id] = st
	}
	return out, rows.Err()
}

// ContinueReading возвращает книги на полке, у которых есть сохранённый
// прогресс чтения (начиная с последних открытых). Книги, дочитанные до 100%,
// и книги без прогресса не включаются.
func (s *DBStore) ContinueReading(ctx context.Context, userID int64, limit int) ([]LibraryBook, error) {
	if userID <= 0 {
		return nil, nil
	}
	if limit <= 0 || limit > 20 {
		limit = 6
	}
	q := s.bind(`SELECT s.book_id, COALESCE(
		(SELECT k.position FROM bookmarks k WHERE k.user_id=s.user_id AND k.book_id=s.book_id AND k.position <> '' AND (k.note IS NULL OR k.note='') ORDER BY k.id LIMIT 1), '') AS pos
		FROM bookshelf s WHERE s.user_id=%s
		ORDER BY COALESCE(s.last_read_at, s.added_at) DESC, s.book_id DESC LIMIT %s`, 2)
	rows, err := s.db.QueryContext(ctx, q, userID, limit*3)
	if err != nil {
		return nil, fmt.Errorf("store: continue reading: %w", err)
	}
	type candidate struct {
		id  int64
		pos string
	}
	var cands []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.pos); err != nil {
			rows.Close()
			return nil, err
		}
		cands = append(cands, c)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]LibraryBook, 0, limit)
	for _, c := range cands {
		if len(out) >= limit {
			break
		}
		if c.pos == "" {
			continue
		}
		percent := parsePercentPosition(c.pos)
		// Для EPUB позиция может быть CFI — считаем книгу начатой. Если
		// известен процент и он 100%, книга уже дочитана.
		if strings.HasPrefix(c.pos, "percent:") && (percent <= 0 || percent >= 100) {
			continue
		}
		book, err := s.GetBook(ctx, c.id)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				continue
			}
			return nil, err
		}
		book.ReadPosition = c.pos
		book.ReadPercent = percent
		book.OnShelf = true
		book.RatingCount, book.RatingAvg = s.bookRatingAgg(ctx, c.id)
		out = append(out, book)
	}
	return out, nil
}

func (s *DBStore) bookRatingAgg(ctx context.Context, bookID int64) (count int64, avg float64) {
	var a sql.NullFloat64
	_ = s.db.QueryRowContext(ctx,
		"SELECT COUNT(*), AVG(score) FROM book_ratings WHERE book_id="+s.ph(1), bookID).Scan(&count, &a)
	if a.Valid {
		avg = a.Float64 / 2.0
	}
	return count, avg
}

// Bookmark — именная закладка пользователя в книге (bookmarks с непустым note).
type Bookmark struct {
	ID       int64  `json:"id"`
	Position string `json:"position"`
	Note     string `json:"note"`
}

// AddBookmark сохраняет именную закладку и возвращает её id.
func (s *DBStore) AddBookmark(ctx context.Context, userID, bookID int64, position, note string) (int64, error) {
	if strings.TrimSpace(position) == "" || strings.TrimSpace(note) == "" {
		return 0, fmt.Errorf("store: bookmark position and note are required")
	}
	var id int64
	if s.kind == config.DBPostgres {
		q := s.bind("INSERT INTO bookmarks (user_id, book_id, position, note) VALUES (%s, %s, %s, %s) RETURNING id", 4)
		if err := s.db.QueryRowContext(ctx, q, userID, bookID, position, note).Scan(&id); err != nil {
			return 0, fmt.Errorf("store: add bookmark: %w", err)
		}
		return id, nil
	}
	q := s.bind("INSERT INTO bookmarks (user_id, book_id, position, note) VALUES (%s, %s, %s, %s)", 4)
	res, err := s.db.ExecContext(ctx, q, userID, bookID, position, note)
	if err != nil {
		return 0, fmt.Errorf("store: add bookmark: %w", err)
	}
	id, err = res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("store: add bookmark id: %w", err)
	}
	return id, nil
}

// ListBookmarks возвращает именные закладки пользователя по книге.
func (s *DBStore) ListBookmarks(ctx context.Context, userID, bookID int64) ([]Bookmark, error) {
	q := s.bind("SELECT id, position, note FROM bookmarks WHERE user_id=%s AND book_id=%s AND note <> '' ORDER BY id", 2)
	rows, err := s.db.QueryContext(ctx, q, userID, bookID)
	if err != nil {
		return nil, fmt.Errorf("store: list bookmarks: %w", err)
	}
	defer rows.Close()
	out := []Bookmark{}
	for rows.Next() {
		var b Bookmark
		if err := rows.Scan(&b.ID, &b.Position, &b.Note); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// DeleteBookmark удаляет именную закладку пользователя.
func (s *DBStore) DeleteBookmark(ctx context.Context, userID, bookID, id int64) error {
	q := s.bind("DELETE FROM bookmarks WHERE id=%s AND user_id=%s AND book_id=%s AND note <> ''", 3)
	if _, err := s.db.ExecContext(ctx, q, id, userID, bookID); err != nil {
		return fmt.Errorf("store: delete bookmark: %w", err)
	}
	return nil
}
