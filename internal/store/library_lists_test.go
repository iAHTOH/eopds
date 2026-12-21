package store

import "testing"

func TestLibraryListsLoadSharedFieldsAndRelations(t *testing.T) {
	st := newTestStore(t)
	ctx := t.Context()
	input := IngestBook{RelPath: "books", Filename: "test.fb2", Format: "fb2", Size: 512,
		Title: "Лесная тропа", Lang: "ru", DocDate: "2024-01-02", Annotation: "Описание",
		Authors: []string{"Автор"}, Genres: []string{"sf"}, SeriesTitle: "Серия", SeriesIndex: 2}
	result, err := st.ImportBook(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	items := func(page LibraryPage, err error) ([]LibraryBook, error) { return page.Items, err }
	for _, test := range []struct {
		name string
		read func() ([]LibraryBook, error)
	}{
		{"list", func() ([]LibraryBook, error) { return items(st.ListBooks(ctx, BooksFilter{}, 1, 25)) }},
		{"search", func() ([]LibraryBook, error) { return items(st.SearchBooks(ctx, "тропа", 1, 25)) }},
		{"suggestions", func() ([]LibraryBook, error) { return st.SuggestBooks(ctx, "серия", "series", 5) }},
		{"recent", func() ([]LibraryBook, error) { return st.RecentBooks(ctx, 3) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			books, err := test.read()
			if err != nil || len(books) != 1 {
				t.Fatalf("books: %+v, %v", books, err)
			}
			b := books[0]
			if b.ID != result.BookID || b.Title != input.Title || b.Format != input.Format ||
				b.Path != input.RelPath || b.Filename != input.Filename || b.Annotation != input.Annotation ||
				b.SizeBytes != input.Size || b.Lang != input.Lang || b.DocDate != input.DocDate {
				t.Fatalf("incorrect projection: %+v", b)
			}
			if len(b.Authors) != 1 || b.Authors[0].Name != input.Authors[0] || len(b.Genres) != 1 ||
				b.Genres[0].Code != input.Genres[0] || len(b.Series) != 1 || b.Series[0].Title != input.SeriesTitle ||
				b.Series[0].Seq != input.SeriesIndex {
				t.Fatalf("incorrect book relations: %+v", b)
			}
		})
	}
}

func TestAuthorListsKeepEmptyNameFilter(t *testing.T) {
	st := newTestStore(t).(*DBStore)
	ctx := t.Context()
	if _, err := st.db.ExecContext(ctx, `INSERT INTO authors (full_name, search_full_name) VALUES ('Без ключа', ''), ('Петров', 'петров')`); err != nil {
		t.Fatal(err)
	}
	if _, total, err := st.ListAuthors(ctx, "", 1, 1); err != nil || total != 2 {
		t.Fatalf("all authors: total %d, %v", total, err)
	}
	list, total, err := st.ListAuthorsByPrefix(ctx, "", false, 1, 1)
	if err != nil || total != 1 || len(list) != 1 || list[0].Title != "Петров" {
		t.Fatalf("authors with searchable names: %+v, total %d, %v", list, total, err)
	}
}
