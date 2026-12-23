package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/iAHTOH/eopds/internal/platform/config"
)

// newTestStoreWithRoot создаёт SQLite in-memory с корнем библиотеки в
// каталоге t.TempDir(): нужно, чтобы проверка «файл ещё на месте»
// отличала переезд от дубликата.
func newTestStoreWithRoot(t *testing.T) (Store, string) {
	t.Helper()
	root := t.TempDir()
	cfg := config.Config{DBType: config.DBSQLite, DBPath: "file::memory:?cache=shared", RootLib: root}
	st, err := Open(context.Background(), cfg, nopLogger{})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, root
}

func touchBook(t *testing.T, root, dir, name string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(dir), name)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("<FictionBook/>"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func keyedBook(dir, name, key string) IngestBook {
	return IngestBook{
		RelPath: dir, BookPath: dir, Filename: name, Format: "fb2",
		Size: 14, Title: "Книга", ContentKey: key,
	}
}

// Переезд книги: файл на прежнем месте исчез, книга нашлась по ключу
// содержимого — запись та же (id сохранён), путь обновился.
func TestImportMovedBookKeepsID(t *testing.T) {
	st, root := newTestStoreWithRoot(t)
	ctx := context.Background()

	touchBook(t, root, "a", "one.fb2")
	r1, err := st.ImportBook(ctx, keyedBook("a", "one.fb2", "k1:aaa"))
	if err != nil {
		t.Fatal(err)
	}
	if !r1.Created {
		t.Fatal("первый импорт должен создать книгу")
	}

	// Файл переехал в другой каталог и переименован.
	if err := os.RemoveAll(filepath.Join(root, "a")); err != nil {
		t.Fatal(err)
	}
	touchBook(t, root, "b", "renamed.fb2")
	r2, err := st.ImportBook(ctx, keyedBook("b", "renamed.fb2", "k1:aaa"))
	if err != nil {
		t.Fatal(err)
	}
	if r2.Created {
		t.Error("переезд не должен создавать новую книгу")
	}
	if r2.BookID != r1.BookID {
		t.Fatalf("id книги изменился при переезде: %d -> %d", r1.BookID, r2.BookID)
	}
	book, err := st.GetBook(ctx, r2.BookID)
	if err != nil {
		t.Fatal(err)
	}
	if book.Path != "b" || book.Filename != "renamed.fb2" {
		t.Errorf("путь не обновился: %s/%s", book.Path, book.Filename)
	}
	if stats, _ := st.Stats(ctx); stats.Books != 1 {
		t.Errorf("в каталоге %d книг, ожидалась 1", stats.Books)
	}
}

// Дубликат: тот же файл лежит ещё и в другой папке. Новая книга не
// создаётся, путь остаётся прежним.
func TestImportDuplicateIsCollapsed(t *testing.T) {
	st, root := newTestStoreWithRoot(t)
	ctx := context.Background()

	touchBook(t, root, "a", "one.fb2")
	if _, err := st.ImportBook(ctx, keyedBook("a", "one.fb2", "k1:bbb")); err != nil {
		t.Fatal(err)
	}
	touchBook(t, root, "dup", "copy.fb2")
	r2, err := st.ImportBook(ctx, keyedBook("dup", "copy.fb2", "k1:bbb"))
	if err != nil {
		t.Fatal(err)
	}
	if r2.Created {
		t.Error("дубликат не должен создавать новую книгу")
	}
	if stats, _ := st.Stats(ctx); stats.Books != 1 {
		t.Errorf("в каталоге %d книг, ожидалась 1", stats.Books)
	}
	book, err := st.GetBook(ctx, r2.BookID)
	if err != nil {
		t.Fatal(err)
	}
	if book.Path != "a" || book.Filename != "one.fb2" {
		t.Errorf("путь дубликата не должен меняться: %s/%s", book.Path, book.Filename)
	}
}

// Ключ не может принадлежать двум книгам: если у книги свой путь, но её
// содержимое совпало с уже известной книгой, ключ остаётся у первой,
// а вторая книга не ломает импорт.
func TestImportContentKeyUnique(t *testing.T) {
	st, root := newTestStoreWithRoot(t)
	ctx := context.Background()

	touchBook(t, root, "a", "one.fb2")
	if _, err := st.ImportBook(ctx, keyedBook("a", "one.fb2", "k1:ccc")); err != nil {
		t.Fatal(err)
	}
	// Вторая книга добавлена до появления ключей (ключ пуст).
	touchBook(t, root, "b", "two.fb2")
	if _, err := st.ImportBook(ctx, keyedBook("b", "two.fb2", "")); err != nil {
		t.Fatal(err)
	}
	// Теперь у неё тот же ключ, что у первой: импорт не должен падать.
	if _, err := st.ImportBook(ctx, keyedBook("b", "two.fb2", "k1:ccc")); err != nil {
		t.Fatalf("импорт с занятым ключом: %v", err)
	}
	if stats, _ := st.Stats(ctx); stats.Books != 2 {
		t.Errorf("в каталоге %d книг, ожидалось 2", stats.Books)
	}
	var owners int
	if err := st.(*DBStore).db.QueryRowContext(ctx, "SELECT COUNT(*) FROM books WHERE content_key = 'k1:ccc'").Scan(&owners); err != nil {
		t.Fatal(err)
	}
	if owners != 1 {
		t.Errorf("ключ k1:ccc записан у %d книг, ожидалась 1", owners)
	}
}

// Без ключа содержимого поведение прежнее: одна и та же пара
// (path, filename) обновляется, новая пара — новая книга.
func TestImportWithoutContentKeyKeepsLegacyBehaviour(t *testing.T) {
	st, root := newTestStoreWithRoot(t)
	ctx := context.Background()

	touchBook(t, root, "a", "one.fb2")
	r1, err := st.ImportBook(ctx, keyedBook("a", "one.fb2", ""))
	if err != nil {
		t.Fatal(err)
	}
	r2, err := st.ImportBook(ctx, keyedBook("a", "one.fb2", ""))
	if err != nil {
		t.Fatal(err)
	}
	if r2.Created || r2.BookID != r1.BookID {
		t.Errorf("повторный импорт без ключа должен обновлять ту же книгу")
	}
	touchBook(t, root, "b", "two.fb2")
	r3, err := st.ImportBook(ctx, keyedBook("b", "two.fb2", ""))
	if err != nil {
		t.Fatal(err)
	}
	if !r3.Created {
		t.Error("книга без ключа по новому пути должна создаваться")
	}
}
