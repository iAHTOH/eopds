package store

import (
	"context"
	"math/rand/v2"
	"time"
)

const randomBookPoolSize = 128

func (s *DBStore) RandomBook(ctx context.Context) (LibraryBook, error) {
	s.randomBookSeen.Store(time.Now().Unix())
	books, err := s.randomBooks.get(ctx, struct{}{}, time.Minute, s.pickRandomBooks)
	if err != nil {
		return LibraryBook{}, err
	}
	if len(books) == 0 {
		return LibraryBook{}, ErrNotFound
	}
	return cloneBook(books[rand.IntN(len(books))]), nil
}

func (s *DBStore) pickRandomBooks(ctx context.Context) ([]LibraryBook, error) {
	q := "SELECT " + detailedBookCols + " FROM books b WHERE b.id IN (SELECT id FROM books ORDER BY RANDOM() LIMIT " + s.ph(1) + ")"
	rows, err := s.db.QueryContext(ctx, q, randomBookPoolSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var books []LibraryBook
	for rows.Next() {
		book, err := scanDetailedBook(rows)
		if err != nil {
			return nil, err
		}
		books = append(books, book)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.fillBookRelations(ctx, books); err != nil {
		return nil, err
	}
	return books, nil
}
