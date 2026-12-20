package store

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"
)

const (
	randomBookPoolSize = 64
	randomBookPoolTTL  = time.Minute
)

// RandomBook выбирает ID из общей выборки, а метаданные читает из БД.
func (s *DBStore) RandomBook(ctx context.Context) (LibraryBook, error) {
	for range 2 {
		id, err := s.randomBookID(ctx)
		if err != nil {
			return LibraryBook{}, err
		}
		book, err := s.GetBook(ctx, id)
		if !errors.Is(err, ErrNotFound) {
			return book, err
		}
		// Книга могла быть удалена после заполнения выборки.
		s.InvalidateRandomBooks()
	}
	return LibraryBook{}, ErrNotFound
}

func (s *DBStore) randomBookID(ctx context.Context) (int64, error) {
	s.randomBookMu.Lock()
	defer s.randomBookMu.Unlock()
	if !time.Now().Before(s.randomBooksUntil) || len(s.randomBookIDs) == 0 {
		ids, err := s.pickRandomBookIDs(ctx)
		if err != nil {
			return 0, err
		}
		s.randomBookIDs = ids
		s.randomBooksUntil = time.Now().Add(randomBookPoolTTL)
	}
	if len(s.randomBookIDs) == 0 {
		return 0, ErrNotFound
	}
	return s.randomBookIDs[rand.IntN(len(s.randomBookIDs))], nil
}

func (s *DBStore) pickRandomBookIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id FROM books ORDER BY RANDOM() LIMIT "+s.ph(1), randomBookPoolSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// InvalidateRandomBooks сбрасывает выборку после изменения состава библиотеки.
func (s *DBStore) InvalidateRandomBooks() {
	s.randomBookMu.Lock()
	defer s.randomBookMu.Unlock()
	s.randomBookIDs = nil
	s.randomBooksUntil = time.Time{}
}
