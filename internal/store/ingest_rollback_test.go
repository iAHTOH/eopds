package store

import (
	"context"
	"testing"
)

func TestImportBooksRollsBackOnlyFailedBook(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t).(*DBStore)
	_, err := st.db.ExecContext(ctx, `CREATE TRIGGER reject_test_book BEFORE INSERT ON book_genres
		WHEN EXISTS (SELECT 1 FROM books WHERE id = NEW.book_id AND filename = 'rejected.fb2')
		BEGIN SELECT RAISE(ABORT, 'rejected book'); END`)
	if err != nil {
		t.Fatal(err)
	}
	book := func(dir, name, author string) IngestBook {
		return IngestBook{RelPath: dir, Filename: name, Format: "fb2", Title: name,
			Authors: []string{author}, Genres: []string{"sf"}}
	}
	result, err := st.ImportBooks(ctx, []IngestBook{
		book("first", "before.fb2", "First Author"),
		book("second", "rejected.fb2", "Second Author"),
		book("second", "after.fb2", "Second Author"),
	})
	if err != nil || result.Created != 2 || result.Errors != 1 ||
		len(result.Failures) != 1 || result.Failures[0].Index != 1 {
		t.Fatalf("batch = %+v, %v", result, err)
	}
	if rejected, err := st.SearchBooks(ctx, "rejected.fb2", 1, 10); err != nil || len(rejected.Items) != 0 {
		t.Fatalf("failed book should have rolled back: %+v, %v", rejected, err)
	}
	after, err := st.SearchBooks(ctx, "after.fb2", 1, 10)
	if err != nil || len(after.Items) != 1 {
		t.Fatalf("book after rollback: %+v, %v", after, err)
	}
	b, err := st.GetBook(ctx, after.Items[0].ID)
	if err != nil || len(b.Authors) != 1 || b.Authors[0].Name != "Second Author" {
		t.Fatalf("book after rollback: %+v, %v", b, err)
	}
	if err := st.verifyBatchIntegrity(ctx); err != nil {
		t.Fatal(err)
	}
}
