package scansvc

import (
	"archive/zip"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/store"
)

type nopLogger struct{}

func (nopLogger) Infof(string, string, ...any)  {}
func (nopLogger) Debugf(string, string, ...any) {}

func newScanStore(t *testing.T) store.Store {
	t.Helper()
	cfg := config.Config{DBType: config.DBSQLite,
		DBPath: "file:scan" + filepath.Base(t.TempDir()) + "?mode=memory&cache=shared"}
	st, err := store.Open(context.Background(), cfg, nopLogger{})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// writeINPX раскладывает INPX-архив с одной строкой индекса (разделитель 0x04).
func writeINPX(t *testing.T, path string) {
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
	line := "Автор,Индекс:" + sep + "sf:" + sep + "Книга из индекса" + sep + sep +
		"0" + sep + "abc123" + sep + "1000" + sep + "abc123" + sep + "0" + sep +
		"fb2" + sep + "2024-01-01" + sep + "ru" + sep + "5" + sep + "\r\n"
	if _, err := io.WriteString(w, line); err != nil {
		t.Fatalf("zip write: %v", err)
	}
	_ = zw.Close()
	_ = f.Close()
}

// TestScanWithINPXUsesIndex — при включённом INPX книги берутся из индекса.
func TestScanWithINPXUsesIndex(t *testing.T) {
	root := t.TempDir()
	lib := filepath.Join(root, "lib")
	if err := os.MkdirAll(filepath.Join(lib, "fb2"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeINPX(t, filepath.Join(lib, "lib.inpx"))

	st := newScanStore(t)
	res, err := Run(context.Background(), st, Options{
		Roots:   []string{root},
		Zip:     true,
		Exts:    []string{".fb2", ".fb2.zip"},
		UseINPX: true,
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.BooksCreated != 1 {
		t.Fatalf("created = %d, want 1 (из индекса)", res.BooksCreated)
	}
	p, err := st.PopularBooks(context.Background(), store.PopularByRating, 1, 10, false)
	if err != nil {
		t.Fatalf("popular: %v", err)
	}
	if len(p.Items) != 1 {
		t.Fatalf("в популярном по рейтингу %d книг, want 1 (LIBRATE=5)", len(p.Items))
	}
	if p.Items[0].Title != "Книга из индекса" {
		t.Fatalf("title = %q", p.Items[0].Title)
	}
}

// TestScanINPXFallbackWhenNoIndex — INPX включён, индекса нет: обычный обход,
// без аварии и без пустого результата.
func TestScanINPXFallbackWhenNoIndex(t *testing.T) {
	root := t.TempDir()
	// Простой FB2 в корне.
	fb2 := `<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
<description><title-info><book-title>Обычная книга</book-title>
<author><first-name>Иван</first-name><last-name>Петров</last-name></author>
</title-info></description>
<body><section><p>Текст</p></section></body></FictionBook>`
	if err := os.WriteFile(filepath.Join(root, "one.fb2"), []byte(fb2), 0o644); err != nil {
		t.Fatal(err)
	}

	st := newScanStore(t)
	res, err := Run(context.Background(), st, Options{
		Roots:   []string{root},
		Zip:     true,
		Exts:    []string{".fb2", ".fb2.zip"},
		UseINPX: true,
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.BooksCreated != 1 {
		t.Fatalf("created = %d, want 1 (файловый fallback)", res.BooksCreated)
	}
	if res.BooksFound != 1 {
		t.Fatalf("found = %d, want 1", res.BooksFound)
	}
}
