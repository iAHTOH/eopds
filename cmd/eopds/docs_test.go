package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDocsEPUBCommand: подкоманда docs-epub собирает книгу из документации
// и пишет её в файл, указанный в --out.
func TestDocsEPUBCommand(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docs, "README.md"), []byte("# Документация\n\n[Как это работает](guide.md)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docs, "guide.md"), []byte("# Руководство\n\nТекст.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "guide.epub")
	if err := runDocsEPUB([]string{"--src", docs, "--root", root, "--out", out}); err != nil {
		t.Fatalf("docs-epub: %v", err)
	}
	zr, err := zip.OpenReader(out)
	if err != nil {
		t.Fatalf("книга не открывается как zip: %v", err)
	}
	defer zr.Close()
	if zr.File[0].Name != "mimetype" {
		t.Fatalf("первым файлом должен идти mimetype, а не %q", zr.File[0].Name)
	}
	names := make(map[string]bool, len(zr.File))
	for _, f := range zr.File {
		names[f.Name] = true
	}
	if !names["OEBPS/ch-01.xhtml"] || !names["OEBPS/ch-02.xhtml"] {
		t.Fatalf("в книге нет глав: %v", names)
	}
}

// TestDocsEPUBRequiresOut: без --out подкоманда должна ругаться, а не
// молча ничего не делать.
func TestDocsEPUBRequiresOut(t *testing.T) {
	if err := runDocsEPUB(nil); err == nil || !strings.Contains(err.Error(), "out") {
		t.Fatalf("ожидалась ошибка про --out, получено %v", err)
	}
}
