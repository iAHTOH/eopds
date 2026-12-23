package scansvc

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/store"
)

func newScanStoreWithRoot(t *testing.T, root string) store.Store {
	t.Helper()
	cfg := config.Config{DBType: config.DBSQLite,
		DBPath:  "file:ckey" + filepath.Base(t.TempDir()) + "?mode=memory&cache=shared",
		RootLib: root}
	st, err := store.Open(context.Background(), cfg, nopLogger{})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func bookIDByTitle(t *testing.T, st store.Store, title string) int64 {
	t.Helper()
	var id int64
	if err := st.(*store.DBStore).DB().QueryRowContext(context.Background(),
		"SELECT id FROM books WHERE title = ?", title).Scan(&id); err != nil {
		t.Fatalf("lookup book %q: %v", title, err)
	}
	return id
}

// Переименование файла сохраняет книгу: ключ содержимого тот же,
// books.id и пользовательские данные не меняются.
func TestScanRenameKeepsBook(t *testing.T) {
	root := t.TempDir()
	st := newScanStoreWithRoot(t, root)
	opts := Options{Roots: []string{root}, Workers: 1, Exts: []string{".fb2"}}

	reviewFile(t, filepath.Join(root, "old.fb2"), reviewFB2("Moving book"))
	if res := reviewRun(t, st, opts); res.BooksCreated != 1 {
		t.Fatalf("первый скан: %+v", res)
	}
	id := bookIDByTitle(t, st, "Moving book")

	// Файл переименован и переехал в подкаталог.
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "old.fb2"), filepath.Join(root, "sub", "new.fb2")); err != nil {
		t.Fatal(err)
	}
	if res := reviewRun(t, st, opts); res.BooksCreated != 0 {
		t.Fatalf("после переименования создана новая книга: %+v", res)
	}
	if got := bookIDByTitle(t, st, "Moving book"); got != id {
		t.Fatalf("id книги изменился: %d -> %d", id, got)
	}
	book, err := st.GetBook(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if book.Filename != "new.fb2" || book.Path != "sub" {
		t.Errorf("путь не обновился: %q/%q", book.Path, book.Filename)
	}
}

// Копия файла в другой папке не создаёт вторую книгу: это дубликат.
func TestScanCollapsesDuplicate(t *testing.T) {
	root := t.TempDir()
	st := newScanStoreWithRoot(t, root)
	opts := Options{Roots: []string{root}, Workers: 1, Exts: []string{".fb2"}}

	reviewFile(t, filepath.Join(root, "one.fb2"), reviewFB2("Single book"))
	if res := reviewRun(t, st, opts); res.BooksCreated != 1 {
		t.Fatalf("первый скан: %+v", res)
	}
	if err := os.MkdirAll(filepath.Join(root, "dup"), 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "one.fb2"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dup", "copy.fb2"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if res := reviewRun(t, st, opts); res.BooksCreated != 0 {
		t.Fatalf("дубликат создал книгу: %+v", res)
	}
	if stats, _ := st.Stats(context.Background()); stats.Books != 1 {
		t.Errorf("в каталоге %d книг, ожидалась 1", stats.Books)
	}
}
