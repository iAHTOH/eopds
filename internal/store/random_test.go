package store

import (
	"errors"
	"slices"
	"testing"
	"time"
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
	source.Filename = "other.fb2"
	second, err := st.ImportBook(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	book, err = st.RandomBook(ctx)
	if err != nil || book.ID != first.BookID || book.Title != "Новый заголовок" {
		t.Fatalf("cached ID and live metadata: %+v, %v", book, err)
	}

	st.randomBooksUntil = time.Time{}
	if _, err := st.RandomBook(ctx); err != nil {
		t.Fatal(err)
	}
	if len(st.randomBookIDs) != 2 || !slices.Contains(st.randomBookIDs, second.BookID) {
		t.Fatalf("expired pool was not rebuilt: %v", st.randomBookIDs)
	}
	if _, err := st.ClearLibrary(ctx); err != nil {
		t.Fatal(err)
	}
	if len(st.randomBookIDs) != 0 {
		t.Fatalf("cleared library retained cached IDs: %v", st.randomBookIDs)
	}
	if _, err := st.RandomBook(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cleared library: %v", err)
	}
}
