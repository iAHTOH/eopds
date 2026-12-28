package store

import (
	"fmt"
	"testing"

	meta "github.com/iAHTOH/eopds/internal/media/metadata"
)

func TestBookSearchLiteralPatterns(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { checkBookSearchLiteralPatterns(t, newTestStore(t)) })
	t.Run("postgres", func(t *testing.T) { checkBookSearchLiteralPatterns(t, newPostgresImportTestStore(t)) })
}

func checkBookSearchLiteralPatterns(t *testing.T, st Store) {
	t.Helper()
	ctx := t.Context()
	const percent, underscore, slash = "Скидка 100% на книги", "Код A_B", `Путь C:\books`
	for i, b := range []struct{ title, author, series string }{
		{percent, underscore, slash},
		{underscore, slash, percent},
		{slash, percent, underscore},
		{"1000 AXB C:books", "1000 AXB C:books", "1000 AXB C:books"},
	} {
		_, err := st.ImportBook(ctx, IngestBook{RelPath: ".", Filename: fmt.Sprintf("%d.fb2", i), Format: "fb2",
			Title: b.title, Authors: []string{b.author}, SeriesTitle: b.series})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ query, title, author, series string }{
		{"%", percent, slash, underscore},
		{"100%", percent, slash, underscore},
		{"_", underscore, percent, slash},
		{" a_b ", underscore, percent, slash},
		{`\`, slash, underscore, percent},
		{`C:\books`, slash, underscore, percent},
	} {
		pg, err := st.SearchBooks(ctx, tc.query, 1, 10)
		if err != nil || pg.Total != 1 || len(pg.Items) != 1 || pg.Items[0].Title != tc.title {
			t.Errorf("SearchBooks(%q): всего %d, получено %d, ожидалась %q, ошибка: %v", tc.query, pg.Total, len(pg.Items), tc.title, err)
		}
		for by, want := range map[string]string{"title": tc.title, "author": tc.author, "series": tc.series} {
			books, err := st.SuggestBooks(ctx, tc.query, by, 5)
			if err != nil || len(books) != 1 || books[0].Title != want {
				t.Errorf("SuggestBooks(%q, %s): получено %d, ожидалась %q, ошибка: %v", tc.query, by, len(books), want, err)
			}
		}
	}
}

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

func TestMissingFormatMetadataPreserved(t *testing.T) {
	checkMissingFormatMetadata(t, newTestStore(t))
}

func checkMissingFormatMetadata(t *testing.T, st Store) {
	t.Helper()
	ctx := t.Context()
	b := IngestBook{RelPath: ".", Filename: "file.pdf", Format: "pdf", Title: "Actual title", Lang: "ru", DocDate: "2020-01-01", Annotation: "Actual annotation", Authors: []string{"Actual author"}, Genres: []string{"sf"}, SeriesTitle: "Actual series"}
	if res, err := st.ImportBooks(ctx, []IngestBook{b}); err != nil || res.Created != 1 {
		t.Fatalf("initial: %+v %v", res, err)
	}
	fallback := IngestBook{RelPath: ".", Filename: "file.pdf", Format: "pdf", Title: "file", Missing: meta.MissingTitle | meta.MissingLanguage | meta.MissingDocDate | meta.MissingAuthors | meta.MissingGenres | meta.MissingSeries | meta.MissingLibraryRating, AnnotationUnavailable: true}
	if res, err := st.ImportBooks(ctx, []IngestBook{fallback}); err != nil || res.Updated != 1 {
		t.Fatalf("update: %+v %v", res, err)
	}
	pg, err := st.SearchBooks(ctx, "Actual title", 1, 20)
	if err != nil || pg.Total != 1 || len(pg.Items) != 1 {
		t.Fatalf("search: %+v %v", pg, err)
	}
	book := pg.Items[0]
	if book.Title != b.Title || book.Lang != b.Lang || book.DocDate != b.DocDate || book.Annotation != b.Annotation || len(book.Authors) != 1 || book.Authors[0].Name != b.Authors[0] || len(book.Genres) != 1 || book.Genres[0].Code != "sf" || len(book.Series) != 1 || book.Series[0].Title != b.SeriesTitle {
		t.Fatalf("metadata was lost: %+v", book)
	}
	// The row importer must follow the same rules as the grouped importer.
	if _, err := st.ImportBook(ctx, fallback); err != nil {
		t.Fatal(err)
	}
	book, err = st.GetBook(ctx, book.ID)
	if err != nil || book.Title != b.Title || book.DocDate != b.DocDate || book.Lang != b.Lang || book.Annotation != b.Annotation {
		t.Fatalf("row update: %+v %v", book, err)
	}
}

func TestLazyDocumentMetadataEnrichesFallback(t *testing.T) {
	checkLazyDocumentEnrichment(t, newTestStore(t).(*DBStore))
}

func checkLazyDocumentEnrichment(t *testing.T, st *DBStore) {
	t.Helper()
	ctx := t.Context()
	id, err := st.ImportBook(ctx, IngestBook{RelPath: ".", Filename: "manual.epub", Format: "epub", Title: "manual", Annotation: "Preserved annotation", Genres: []string{"sf"}})
	if err != nil {
		t.Fatal(err)
	}
	book, err := st.GetBook(ctx, id.BookID)
	if err != nil || len(book.Genres) != 1 {
		t.Fatalf("initial: %+v %v", book, err)
	}
	genreID := book.Genres[0].ID
	if err := st.SetBookGenres(ctx, book.ID, []int64{genreID}); err != nil {
		t.Fatal(err)
	}
	data := meta.BookData{Title: "Technical manual", Authors: []string{"First author"}, Genres: []string{"det"}, Series: &meta.Series{Title: "Technical series", Index: 2}, Lang: "ru", DocDate: "2023-01-02", Annotation: "Embedded annotation"}
	if err := st.saveBookMetadata(ctx, &book, data); err != nil {
		t.Fatal(err)
	}
	if book.Title != data.Title || book.Lang != data.Lang || book.DocDate != data.DocDate || book.Annotation != "Preserved annotation" || len(book.Authors) != 1 || book.Authors[0].Name != "First author" || len(book.Series) != 1 || book.Series[0].Title != "Technical series" || len(book.Genres) != 1 || book.Genres[0].ID != genreID {
		t.Fatalf("enriched book: %+v", book)
	}
	if needsBookMetadata(&book) {
		t.Fatal("metadata must not be loaded again after successful enrichment")
	}
	if err := st.saveBookMetadata(ctx, &book, meta.BookData{Title: "Different title", Authors: []string{"Other author"}, Genres: []string{"det"}, Annotation: "Other annotation"}); err != nil {
		t.Fatal(err)
	}
	if book.Title != data.Title || book.Annotation != "Preserved annotation" || len(book.Authors) != 1 || book.Authors[0].Name != "First author" || len(book.Genres) != 1 || book.Genres[0].ID != genreID {
		t.Fatalf("existing data was replaced: %+v", book)
	}
}
