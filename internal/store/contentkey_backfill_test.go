package store

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/iAHTOH/eopds/internal/media/contentkey"
)

// writeZipBook кладёт в архив одну книгу-запись и возвращает её ключ.
func writeZipBook(t *testing.T, path, entry string, data []byte) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(entry)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	return contentkey.KeyZipEntry(zr.File[0])
}

// Дозаполнение считает ключи и для файла на диске, и для книги внутри ZIP.
func TestBackfillContentKeys(t *testing.T) {
	st, root := newTestStoreWithRoot(t)
	ctx := context.Background()

	data := []byte("<FictionBook><description><title-info><book-title>Old book</book-title></title-info></description></FictionBook>")
	if err := os.MkdirAll(filepath.Join(root, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a", "old.fb2"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	wantFile, err := contentkey.KeyFile(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	wantZip := writeZipBook(t, filepath.Join(root, "arch.zip"), "inside.fb2", []byte("<FictionBook>zip</FictionBook>"))

	// Книги добавлены до появления ключей.
	r1, err := st.ImportBook(ctx, IngestBook{RelPath: "a", BookPath: "a", Filename: "old.fb2", Format: "fb2", Size: int64(len(data)), Title: "Old book"})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := st.ImportBook(ctx, IngestBook{RelPath: ".", BookPath: "arch.zip", Filename: "inside.fb2", Format: "fb2", Size: 30, Title: "Zip book"})
	if err != nil {
		t.Fatal(err)
	}
	if pending, err := st.ContentKeysPending(ctx); err != nil || pending != 2 {
		t.Fatalf("без ключей ожидались 2 книги, получено %d (%v)", pending, err)
	}

	stats, err := st.BackfillContentKeys(ctx, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Keyed != 2 || stats.Missing != 0 || stats.Errors != 0 || stats.Duplicates != 0 {
		t.Fatalf("итог дозаполнения: %+v", stats)
	}
	if pending, _ := st.ContentKeysPending(ctx); pending != 0 {
		t.Errorf("осталось книг без ключа: %d", pending)
	}
	check := func(id int64, want string) {
		t.Helper()
		var got string
		if err := st.(*DBStore).db.QueryRowContext(ctx, "SELECT content_key FROM books WHERE id = ?", id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("book %d: content_key = %q, want %q", id, got, want)
		}
	}
	check(r1.BookID, wantFile)
	check(r2.BookID, wantZip)
}

// Одинаковые файлы, добавленные до появления ключей, схлопываются:
// книга остаётся одна, полка и оценка переезжают на неё.
func TestBackfillCollapsesDuplicate(t *testing.T) {
	st, root := newTestStoreWithRoot(t)
	ctx := context.Background()
	userID, err := st.CreateRootAdmin(ctx, "root", "hash", "root@example.org")
	if err != nil {
		t.Fatal(err)
	}

	data := []byte("<FictionBook>duplicate</FictionBook>")
	for _, dir := range []string{"a", "b"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, dir, "book.fb2"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	first, err := st.ImportBook(ctx, IngestBook{RelPath: "a", BookPath: "a", Filename: "book.fb2", Format: "fb2", Size: int64(len(data)), Title: "Duplicate"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.ImportBook(ctx, IngestBook{RelPath: "b", BookPath: "b", Filename: "book.fb2", Format: "fb2", Size: int64(len(data)), Title: "Duplicate"})
	if err != nil {
		t.Fatal(err)
	}
	// Пользовательские данные — у той книги, которая окажется дубликатом.
	if err := st.AddToShelf(ctx, userID, second.BookID); err != nil {
		t.Fatal(err)
	}
	if err := st.SetBookRating(ctx, second.BookID, userID, 8); err != nil {
		t.Fatal(err)
	}

	stats, err := st.BackfillContentKeys(ctx, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Duplicates != 1 || stats.Keyed != 1 {
		t.Fatalf("итог дозаполнения: %+v", stats)
	}
	if s, _ := st.Stats(ctx); s.Books != 1 {
		t.Fatalf("в каталоге %d книг, ожидалась 1", s.Books)
	}
	// Данные переехали на оставшуюся книгу.
	var shelf int
	if err := st.(*DBStore).db.QueryRowContext(ctx, "SELECT COUNT(*) FROM bookshelf WHERE book_id = ?", first.BookID).Scan(&shelf); err != nil {
		t.Fatal(err)
	}
	if shelf != 1 {
		t.Errorf("полка не перенесена: %d записей у книги %d", shelf, first.BookID)
	}
	summary, err := st.BookRatingSummary(ctx, first.BookID, userID)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Count != 1 {
		t.Errorf("оценка не перенесена: count=%d", summary.Count)
	}
}
