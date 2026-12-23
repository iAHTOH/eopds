package store

import (
	"archive/zip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/iAHTOH/eopds/internal/media/contentkey"
)

// ContentKeyStats — итог дозаполнения ключей содержимого книг.
type ContentKeyStats struct {
	Total      int64 `json:"total"`      // книг без ключа на начало
	Processed  int64 `json:"processed"`  // просмотрено
	Keyed      int64 `json:"keyed"`      // ключ посчитан
	Duplicates int64 `json:"duplicates"` // схлопнуто дубликатов
	Missing    int64 `json:"missing"`    // файл не найден
	Errors     int64 `json:"errors"`     // файл не читается
}

// ContentKeysPending сообщает, сколько книг ещё без ключа содержимого.
func (s *DBStore) ContentKeysPending(ctx context.Context) (int64, error) {
	var n int64
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM books WHERE content_key = ''").Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count books without content key: %w", err)
	}
	return n, nil
}

// BackfillContentKeys считает ключи содержимого для книг, у которых их нет
// (старые книги и книги из INPX-индекса). limit > 0 ограничивает число
// обработанных книг за вызов. Найденные дубликаты (тот же ключ у другой
// книги) схлопываются: пользовательские данные переносятся, лишняя запись
// удаляется.
func (s *DBStore) BackfillContentKeys(ctx context.Context, limit int, onProgress func(done, total int)) (ContentKeyStats, error) {
	var stats ContentKeyStats
	total, err := s.ContentKeysPending(ctx)
	if err != nil {
		return stats, err
	}
	stats.Total = total
	if total == 0 {
		return stats, nil
	}

	archives := newZipKeyCache(4)
	defer archives.close()

	const batchSize = 200
	var lastID int64
	for {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		if limit > 0 && stats.Processed >= int64(limit) {
			return stats, nil
		}
		rows, err := s.db.QueryContext(ctx,
			s.bind("SELECT id, path, filename FROM books WHERE content_key = '' AND id > %s ORDER BY id LIMIT %s", 2),
			lastID, batchSize)
		if err != nil {
			return stats, fmt.Errorf("store: list books without content key: %w", err)
		}
		type item struct {
			id             int64
			path, filename string
		}
		var items []item
		for rows.Next() {
			var it item
			if err := rows.Scan(&it.id, &it.path, &it.filename); err != nil {
				rows.Close()
				return stats, err
			}
			items = append(items, it)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return stats, err
		}
		rows.Close()
		if len(items) == 0 {
			return stats, nil
		}

		for _, it := range items {
			if err := ctx.Err(); err != nil {
				return stats, err
			}
			if limit > 0 && stats.Processed >= int64(limit) {
				return stats, nil
			}
			lastID = it.id
			stats.Processed++
			key, kerr := s.bookContentKey(it.path, it.filename, archives)
			if kerr != nil {
				if os.IsNotExist(kerr) {
					stats.Missing++
				} else {
					stats.Errors++
				}
				continue
			}
			dup, aerr := s.applyContentKey(ctx, it.id, key)
			if aerr != nil {
				stats.Errors++
				continue
			}
			if dup {
				stats.Duplicates++
			} else {
				stats.Keyed++
			}
			if onProgress != nil {
				onProgress(int(stats.Processed), int(total))
			}
		}
	}
}

// EnsureContentKeys досчитывает ключи для указанных книг (например, перед
// резервным копированием: в паспорт книг ключ обязателен).
func (s *DBStore) EnsureContentKeys(ctx context.Context, ids []int64) (ContentKeyStats, error) {
	var stats ContentKeyStats
	if len(ids) == 0 {
		return stats, nil
	}
	archives := newZipKeyCache(4)
	defer archives.close()
	const chunk = 400
	for start := 0; start < len(ids); start += chunk {
		end := start + chunk
		if end > len(ids) {
			end = len(ids)
		}
		part := ids[start:end]
		var list string
		args := make([]any, 0, len(part))
		for i, id := range part {
			if i > 0 {
				list += ", "
			}
			list += s.ph(len(args) + 1)
			args = append(args, id)
		}
		q := s.bind("SELECT id, path, filename FROM books WHERE content_key = '' AND id IN ("+list+")", len(args))
		rows, err := s.db.QueryContext(ctx, q, args...)
		if err != nil {
			return stats, fmt.Errorf("store: list books for content key: %w", err)
		}
		type item struct {
			id             int64
			path, filename string
		}
		var items []item
		for rows.Next() {
			var it item
			if err := rows.Scan(&it.id, &it.path, &it.filename); err != nil {
				rows.Close()
				return stats, err
			}
			items = append(items, it)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return stats, err
		}
		rows.Close()
		for _, it := range items {
			stats.Processed++
			key, kerr := s.bookContentKey(it.path, it.filename, archives)
			if kerr != nil {
				if os.IsNotExist(kerr) {
					stats.Missing++
				} else {
					stats.Errors++
				}
				continue
			}
			dup, aerr := s.applyContentKey(ctx, it.id, key)
			if aerr != nil {
				stats.Errors++
				continue
			}
			if dup {
				stats.Duplicates++
			} else {
				stats.Keyed++
			}
		}
	}
	return stats, nil
}

// bookContentKey считает ключ содержимого книги по её файлу в библиотеке.
// Обычный файл лежит в каталоге path, книга из архива — записью внутри
// ZIP-файла path (так хранят и ZIP-каталоги, и INPX-индекс).
func (s *DBStore) bookContentKey(path, filename string, archives *zipKeyCache) (string, error) {
	base := s.diskBookPath(path)
	fi, err := os.Stat(base)
	if err != nil {
		return "", err
	}
	if fi.IsDir() {
		f, err := os.Open(filepath.Join(base, filepath.FromSlash(filename)))
		if err != nil {
			return "", err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return "", err
		}
		return contentkey.KeyFile(f, st.Size())
	}
	zr, err := archives.open(base)
	if err != nil {
		return "", err
	}
	zf := findZipBook(zr.File, filename)
	if zf == nil {
		return "", fmt.Errorf("store: запись %q не найдена в архиве %s", filename, path)
	}
	return contentkey.KeyZipEntry(zf), nil
}

// applyContentKey записывает ключ книге id. Если ключ уже принадлежит
// другой книге, это дубликат: данные переносятся на неё, лишняя запись
// удаляется.
func (s *DBStore) applyContentKey(ctx context.Context, id int64, key string) (duplicate bool, err error) {
	if key == "" {
		return false, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("store: apply content key tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var owner int64
	err = tx.QueryRowContext(ctx, s.bind("SELECT id FROM books WHERE content_key = %s", 1), key).Scan(&owner)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if _, err := tx.ExecContext(ctx, s.bind("UPDATE books SET content_key = %s WHERE id = %s", 2), key, id); err != nil {
			return false, fmt.Errorf("store: set content key: %w", err)
		}
		return false, tx.Commit()
	case err != nil:
		return false, fmt.Errorf("store: lookup content key owner: %w", err)
	case owner == id:
		return false, tx.Commit()
	}
	if err := s.mergeDuplicateBook(ctx, tx, id, owner); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// mergeDuplicateBook переносит пользовательские данные книги dup на target
// и удаляет dup: одинаковые файлы должны давать одну книгу.
func (s *DBStore) mergeDuplicateBook(ctx context.Context, tx *sql.Tx, dupID, targetID int64) error {
	// Закладки и отзывы переносим как есть: уникальных ключей у них нет.
	for _, q := range []string{
		"UPDATE bookmarks SET book_id = %s WHERE book_id = %s",
		"UPDATE book_comments SET book_id = %s WHERE book_id = %s",
	} {
		if _, err := tx.ExecContext(ctx, s.bind(q, 2), targetID, dupID); err != nil {
			return fmt.Errorf("store: merge duplicate book: %w", err)
		}
	}
	// Записи с уникальностью по (книга, пользователь или жанр): переносим
	// только те, которых у целевой книги ещё нет.
	merges := []struct{ insert, del string }{
		{"INSERT INTO book_genres (book_id, genre_id) SELECT %s, genre_id FROM book_genres WHERE book_id = %s ON CONFLICT DO NOTHING",
			"DELETE FROM book_genres WHERE book_id = %s"},
		{"INSERT INTO bookshelf (user_id, book_id, added_at, last_read_at) SELECT user_id, %s, added_at, last_read_at FROM bookshelf WHERE book_id = %s ON CONFLICT DO NOTHING",
			"DELETE FROM bookshelf WHERE book_id = %s"},
		{"INSERT INTO book_ratings (book_id, user_id, score, created_at, updated_at) SELECT %s, user_id, score, created_at, updated_at FROM book_ratings WHERE book_id = %s ON CONFLICT DO NOTHING",
			"DELETE FROM book_ratings WHERE book_id = %s"},
		{"INSERT INTO downloads (book_id, user_id, downloaded_at, format) SELECT %s, user_id, downloaded_at, format FROM downloads WHERE book_id = %s ON CONFLICT DO NOTHING",
			"DELETE FROM downloads WHERE book_id = %s"},
	}
	for _, m := range merges {
		if _, err := tx.ExecContext(ctx, s.bind(m.insert, 2), targetID, dupID); err != nil {
			return fmt.Errorf("store: merge duplicate book: %w", err)
		}
		if _, err := tx.ExecContext(ctx, s.bind(m.del, 1), dupID); err != nil {
			return fmt.Errorf("store: merge duplicate book: %w", err)
		}
	}
	// Оставшиеся связи (авторы, серии, обложки, кэш аннотаций) уходят
	// каскадом вместе с книгой.
	if _, err := tx.ExecContext(ctx, s.bind("DELETE FROM books WHERE id = %s", 1), dupID); err != nil {
		return fmt.Errorf("store: delete duplicate book: %w", err)
	}
	return nil
}

// zipKeyCache держит несколько открытых архивов: при дозаполнении книги
// одного архива идут подряд, и центральный каталог читается один раз.
type zipKeyCache struct {
	mu    sync.Mutex
	max   int
	order []string
	open_ map[string]*zip.ReadCloser
}

func newZipKeyCache(max int) *zipKeyCache {
	return &zipKeyCache{max: max, open_: make(map[string]*zip.ReadCloser)}
}

func (c *zipKeyCache) open(path string) (*zip.ReadCloser, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if zr, ok := c.open_[path]; ok {
		return zr, nil
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	for len(c.order) >= c.max {
		old := c.order[0]
		c.order = c.order[1:]
		_ = c.open_[old].Close()
		delete(c.open_, old)
	}
	c.open_[path] = zr
	c.order = append(c.order, path)
	return zr, nil
}

func (c *zipKeyCache) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for path, zr := range c.open_ {
		_ = zr.Close()
		delete(c.open_, path)
	}
	c.order = nil
}
