package store

import (
	"errors"
	"slices"
	"testing"
)

func TestRandomBookPool(t *testing.T) {
	st := newTestStore(t).(*DBStore)
	ctx := t.Context()
	if _, err := st.RandomBook(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty library: %v", err)
	}
	source := IngestBook{RelPath: ".", Filename: "test.fb2", Format: "fb2", Title: "Первый заголовок"}
	first, err := st.ImportBook(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	book, err := st.RandomBook(ctx)
	if err != nil || book.ID != first.BookID {
		t.Fatalf("first book: %+v, %v", book, err)
	}
	source.Title = "Новый заголовок"
	if _, err := st.ImportBook(ctx, source); err != nil {
		t.Fatal(err)
	}
	book, err = st.RandomBook(ctx)
	if err != nil || book.ID != first.BookID || book.Title != "Новый заголовок" {
		t.Fatalf("invalidated metadata: %+v, %v", book, err)
	}
	source.Filename = "other.fb2"
	second, err := st.ImportBook(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RandomBook(ctx); err != nil {
		t.Fatal(err)
	}
	pool := st.randomBooks.entries[struct{}{}].value
	if len(pool) != 2 || !slices.ContainsFunc(pool, func(b LibraryBook) bool { return b.ID == second.BookID }) {
		t.Fatalf("pool was not rebuilt: %v", pool)
	}
	if _, err := st.ClearLibrary(ctx); err != nil {
		t.Fatal(err)
	}
	if len(st.randomBooks.entries) != 0 {
		t.Fatalf("cleared library retained cache: %v", st.randomBooks.entries)
	}
	if _, err := st.RandomBook(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cleared library: %v", err)
	}
}
