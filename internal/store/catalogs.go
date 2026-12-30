package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
)

// Catalog — узел каталога (папка или zip). Kind: 0=dir, 1=zip, 2=inpx.
type Catalog struct {
	ID       int64
	ParentID int64 // 0 — корень
	Name     string
	Path     string
	Kind     int
	Books    int64 // количество книг непосредственно в этом узле
	Children int64 // количество прямых дочерних каталогов/папок
}

type CatalogPage struct {
	Catalog  Catalog
	Children []Catalog
	Books    LibraryPage
}

// ListRootCatalogs возвращает каталоги верхнего уровня (parent_id IS NULL),
// упорядоченные по имени. Каждый содержит число книг и детей.
func (s *DBStore) ListRootCatalogs(ctx context.Context) ([]Catalog, error) {
	catalogs, err := s.rootCatalogs.get(ctx, struct{}{}, pageCacheTTL, s.loadRootCatalogs)
	return slices.Clone(catalogs), err
}

func (s *DBStore) loadRootCatalogs(ctx context.Context) ([]Catalog, error) {
	q := "SELECT c.id, COALESCE(c.parent_id,0), c.name, c.path, c.kind, " +
		"(SELECT COUNT(*) FROM books b WHERE b.catalog_id = c.id), " +
		"(SELECT COUNT(*) FROM catalogs cc WHERE cc.parent_id = c.id) " +
		"FROM catalogs c WHERE c.parent_id IS NULL ORDER BY c.name"
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("store: root catalogs: %w", err)
	}
	defer rows.Close()
	var out []Catalog
	for rows.Next() {
		var c Catalog
		if err := rows.Scan(&c.ID, &c.ParentID, &c.Name, &c.Path, &c.Kind, &c.Books, &c.Children); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *DBStore) GetCatalog(ctx context.Context, id int64) (Catalog, error) {
	var c Catalog
	q := "SELECT c.id, COALESCE(c.parent_id,0), c.name, c.path, c.kind, " +
		"(SELECT COUNT(*) FROM books b WHERE b.catalog_id = c.id), " +
		"(SELECT COUNT(*) FROM catalogs cc WHERE cc.parent_id = c.id) " +
		"FROM catalogs c WHERE c.id = " + s.ph(1)
	err := s.db.QueryRowContext(ctx, q, id).Scan(&c.ID, &c.ParentID, &c.Name, &c.Path, &c.Kind, &c.Books, &c.Children)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Catalog{}, ErrNotFound
		}
		return Catalog{}, err
	}
	return c, nil
}

// ListChildCatalogs возвращает прямые подэлементы каталога (подпапки/zip),
// упорядоченные: сначала папки, затем zip, внутри — по имени.
func (s *DBStore) ListChildCatalogs(ctx context.Context, parentID int64) ([]Catalog, error) {
	q := "SELECT c.id, COALESCE(c.parent_id,0), c.name, c.path, c.kind, " +
		"(SELECT COUNT(*) FROM books b WHERE b.catalog_id = c.id), " +
		"(SELECT COUNT(*) FROM catalogs cc WHERE cc.parent_id = c.id) " +
		"FROM catalogs c WHERE c.parent_id = " + s.ph(1) + " ORDER BY c.kind, c.name"
	rows, err := s.db.QueryContext(ctx, q, parentID)
	if err != nil {
		return nil, fmt.Errorf("store: child catalogs: %w", err)
	}
	defer rows.Close()
	var out []Catalog
	for rows.Next() {
		var c Catalog
		if err := rows.Scan(&c.ID, &c.ParentID, &c.Name, &c.Path, &c.Kind, &c.Books, &c.Children); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListBooksInCatalog возвращает книги, лежащие непосредственно в узле
// (catalog_id = id), постранично, по алфавиту названия.
func (s *DBStore) ListBooksInCatalog(ctx context.Context, catalogID int64, page, size int) (LibraryPage, error) {
	return s.ListBooks(ctx, BooksFilter{CatalogID: &catalogID}, page, size)
}

// SuggestBooks — быстрый поиск книг для автоподсказок (минимум полей).
// by: "title" (по названию), "author" (по автору), "series" (по серии).
// Возвращает до limit книг с авторами и аннотацией.
func (s *DBStore) SuggestBooks(ctx context.Context, q, by string, limit int) ([]LibraryBook, error) {
	filter := nameContains(q)
	if filter.value == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 20 {
		limit = 5
	}
	var where string
	args := []any{filter.value}
	switch by {
	case "author":
		where = "EXISTS (SELECT 1 FROM book_authors ba JOIN authors a ON a.id = ba.author_id " +
			"WHERE ba.book_id = b.id AND " + filter.condition("a.search_full_name", s.ph(1)) + ")"
	case "series":
		where = "EXISTS (SELECT 1 FROM book_series bs JOIN series se ON se.id = bs.series_id " +
			"WHERE bs.book_id = b.id AND " + filter.condition("se.search_title", s.ph(1)) + ")"
	case "all":
		args = []any{filter.value, filter.value, filter.value}
		where = "(" + filter.condition("b.search_title", s.ph(1)) +
			" OR EXISTS (SELECT 1 FROM book_authors ba JOIN authors a ON a.id = ba.author_id " +
			"WHERE ba.book_id = b.id AND " + filter.condition("a.search_full_name", s.ph(2)) + ")" +
			" OR EXISTS (SELECT 1 FROM book_series bs JOIN series se ON se.id = bs.series_id " +
			"WHERE bs.book_id = b.id AND " + filter.condition("se.search_title", s.ph(3)) + "))"
	default: // title
		where = filter.condition("b.search_title", s.ph(1))
	}
	args = append(args, limit)
	sqlText := "SELECT " + bookCols + " " +
		"FROM books b WHERE " + where + " ORDER BY b.search_title, b.id LIMIT " + s.ph(len(args))
	rows, err := s.db.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, fmt.Errorf("store: suggest books: %w", err)
	}
	return s.readBookList(ctx, rows)
}
