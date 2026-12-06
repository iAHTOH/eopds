package store

import (
	"context"
	"testing"
)

// TestLinkManyInsertsAllRows — linkMany пишет несколько связей одним запросом
// и игнорирует дубликаты.
func TestLinkManyInsertsAllRows(t *testing.T) {
	plain := newTestStore(t)
	st := plain.(*DBStore)
	ctx := context.Background()

	if _, err := st.ImportBooks(ctx, []IngestBook{
		{RelPath: "x", Filename: "a.fb2", Title: "A", Format: "fb2",
			Authors: []string{"Автор1", "Автор2", "Автор3"}},
	}); err != nil {
		t.Fatalf("import: %v", err)
	}
	var bookID int64
	if err := st.db.QueryRowContext(ctx, "SELECT id FROM books WHERE filename = 'a.fb2'").Scan(&bookID); err != nil {
		t.Fatalf("book id: %v", err)
	}
	var n int
	if err := st.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM book_authors WHERE book_id = ?", bookID).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 3 {
		t.Fatalf("связей с авторами = %d, want 3", n)
	}

	// Повторная вставка тех же связей не должна падать и не должна дублировать.
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows := make([]any, 0, 6)
	var ids []int64
	rs, err := tx.QueryContext(ctx, "SELECT author_id FROM book_authors WHERE book_id = ?", bookID)
	if err != nil {
		t.Fatalf("sel authors: %v", err)
	}
	for rs.Next() {
		var id int64
		if err := rs.Scan(&id); err != nil {
			t.Fatalf("scan: %v", err)
		}
		ids = append(ids, id)
	}
	_ = rs.Close()
	for _, id := range ids {
		rows = append(rows, bookID, id)
	}
	if err := st.linkMany(ctx, tx, "INSERT INTO book_authors (book_id, author_id)", 2, rows); err != nil {
		t.Fatalf("linkMany повторно: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if err := st.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM book_authors WHERE book_id = ?", bookID).Scan(&n); err != nil {
		t.Fatalf("count2: %v", err)
	}
	if n != 3 {
		t.Fatalf("после повторной вставки связей = %d, want 3", n)
	}
}

// TestLinkManyRejectsBadShape — защита от неверного числа значений.
func TestLinkManyRejectsBadShape(t *testing.T) {
	plain := newTestStore(t)
	st := plain.(*DBStore)
	ctx := context.Background()
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("tx: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := st.linkMany(ctx, tx, "INSERT INTO book_authors (book_id, author_id)", 2,
		[]any{int64(1)}); err == nil {
		t.Fatalf("ожидалась ошибка при неполной строке")
	}
}
