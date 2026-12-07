package scansvc

import (
	"archive/zip"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// writeINPXWithTitle раскладывает INPX-архив с одной строкой индекса.
// title — название книги; остальные поля заполняются минимально.
// Разделитель полей индекса — байт 0x04 (см. пакет inpx).
func writeINPXWithTitle(t *testing.T, path, title string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create inpx: %v", err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("x.inp")
	if err != nil {
		t.Fatalf("zip create: %v", err)
	}
	sep := "\x04"
	line := "Автор,Индекс:" + sep + "sf:" + sep + title + sep + sep +
		"0" + sep + "abc123" + sep + "1000" + sep + "abc123" + sep + "0" + sep +
		"fb2" + sep + "2024-01-01" + sep + "ru" + sep + "5" + sep + "\r\n"
	if _, err := io.WriteString(w, line); err != nil {
		t.Fatalf("zip write: %v", err)
	}
	_ = zw.Close()
	_ = f.Close()
}

// TestScanINPXLeavesLazyMetadataUnloaded — сканирование по индексу НЕ должно
// заполнять ленивые поля (аннотацию и переводчика): в индексе их нет, а
// читать ради них файлы во время скана нельзя (700k файлов).
//
// Аннотация остаётся пустой, а флаг annotation_loaded — NULL ("ещё не
// читали файл"), чтобы карточка книги дочитала её при первом открытии
// (см. store.BookCover). Если флаг случайно выставить, аннотация из файла
// не появится уже никогда.
func TestScanINPXLeavesLazyMetadataUnloaded(t *testing.T) {
	const title = "Книга из индекса без аннотации"
	root := t.TempDir()
	lib := filepath.Join(root, "lib")
	if err := os.MkdirAll(filepath.Join(lib, "fb2"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeINPXWithTitle(t, filepath.Join(lib, "lib.inpx"), title)

	st := newScanStore(t)
	if _, err := Run(context.Background(), st, Options{
		Roots:   []string{root},
		Zip:     true,
		Exts:    []string{".fb2", ".fb2.zip"},
		UseINPX: true,
	}); err != nil {
		t.Fatalf("run: %v", err)
	}

	ctx := context.Background()
	page, err := st.SearchBooks(ctx, title, 1, 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("найдено %d книг, ожидалась 1", len(page.Items))
	}
	book, err := st.GetBook(ctx, page.Items[0].ID)
	if err != nil {
		t.Fatalf("get book: %v", err)
	}
	if book.Annotation != "" {
		t.Errorf("после INPX-скана аннотация должна быть пустой, получено %q", book.Annotation)
	}
	if book.AnnotationLoaded {
		t.Error("после INPX-скана annotation_loaded должен быть NULL (файл не читали)")
	}
	if book.TranslatorLoaded {
		t.Error("после INPX-скана переводчик не должен считаться прочитанным")
	}
}
