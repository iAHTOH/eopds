package inpxadapter

import (
	"archive/zip"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	meta "github.com/iAHTOH/eopds/internal/media/metadata"
)

// writeINPX создаёт INPX-архив с одной строкой индекса.
func writeINPX(t *testing.T, path string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("x.inp")
	if err != nil {
		t.Fatalf("zip create: %v", err)
	}
	sep := string(rune(0x04))
	line := strings.Join([]string{
		"Автор,И:", "sf:", "Книга", "", "2", "42", "1234", "42", "0",
		"fb2", "2020-01-01", "ru", "4", "",
	}, sep) + "\r\n"
	if _, err := io.WriteString(w, line); err != nil {
		t.Fatalf("zip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	_ = f.Close()
}

func TestRunReadsINPX(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "lib")
	if err := os.MkdirAll(filepath.Join(dir, "fb2"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeINPX(t, filepath.Join(dir, "lib.inpx"))

	var got []meta.Record
	res, err := Run(context.Background(), Options{
		Root: root,
		Emit: func(r meta.Record) { got = append(got, r) },
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.BooksDone != 1 {
		t.Fatalf("books done = %d, want 1", res.BooksDone)
	}
	if len(got) != 1 {
		t.Fatalf("records = %d, want 1", len(got))
	}
	r := got[0]
	if r.Title != "Книга" || r.LibRate != 8 {
		t.Fatalf("record: %+v", r)
	}
	// Архивы книг лежат в подкаталоге fb2.
	if r.BookPath != "lib/fb2/42.zip" {
		t.Fatalf("book path: %q", r.BookPath)
	}
	if r.RelPath != "lib" {
		t.Fatalf("rel path: %q", r.RelPath)
	}
}

func TestRunWithoutINPXIsNoop(t *testing.T) {
	root := t.TempDir()
	var n int
	res, err := Run(context.Background(), Options{
		Root: root,
		Emit: func(meta.Record) { n++ },
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if n != 0 || res.BooksDone != 0 || res.Archives != 0 {
		t.Fatalf("expected empty result, got n=%d res=%+v", n, res)
	}
}

func TestHasINPX(t *testing.T) {
	root := t.TempDir()
	if HasINPX(root) {
		t.Fatalf("HasINPX on empty dir = true")
	}
	writeINPX(t, filepath.Join(root, "a.inpx"))
	if !HasINPX(root) {
		t.Fatalf("HasINPX after adding file = false")
	}
}
