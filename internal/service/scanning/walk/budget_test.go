package walk

import (
	"archive/zip"
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestReadZipEntryRejectsOversizedHeader(t *testing.T) {
	f := &zip.File{FileHeader: zip.FileHeader{UncompressedSize64: maxZipEntry + 1}}
	if _, _, err := readZipEntry(context.Background(), f); err == nil {
		t.Fatal("ожидалась ошибка для записи сверх лимита размера")
	}
}

func TestReadZipEntryUsesAndReleasesBudget(t *testing.T) {
	root := t.TempDir()
	zipPath := filepath.Join(root, "one.zip")
	const content = "hello zip entry"
	if err := writeZip(t, zipPath, "a.fb2", content); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	data, tokens, err := readZipEntry(context.Background(), zr.File[0])
	if err != nil {
		t.Fatalf("readZipEntry: %v", err)
	}
	if string(data) != content {
		t.Fatalf("data = %q, want %q", data, content)
	}
	if tokens <= 0 {
		t.Fatalf("tokens = %d, ожидалось > 0", tokens)
	}
	if got := zipReadBudget.usedTokens(); got != tokens {
		t.Fatalf("usedTokens = %d, want %d", got, tokens)
	}
	zipReadBudget.release(tokens)
	if got := zipReadBudget.usedTokens(); got != 0 {
		t.Fatalf("после release usedTokens = %d, want 0", got)
	}
}

func TestZipScanReleasesMemoryBudget(t *testing.T) {
	root := t.TempDir()
	zipPath := filepath.Join(root, "coll.zip")
	if err := writeZip(t, zipPath, "book.fb2", sampleFB2); err != nil {
		t.Fatal(err)
	}
	recs := runOnceZ(t, root, nil, false)
	if got := countBooks(recs); got != 1 {
		t.Fatalf("книг из zip = %d, ожидалось 1", got)
	}
	if got := zipReadBudget.usedTokens(); got != 0 {
		t.Fatalf("после скана бюджет занят: %d токенов", got)
	}
}

func TestMemoryBudgetAcquireRelease(t *testing.T) {
	unit := int64(64 << 10)
	b := newMemoryBudget(2*unit, unit)
	ctx := context.Background()
	if err := b.acquireTokens(ctx, 2); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if got := b.usedTokens(); got != 2 {
		t.Fatalf("used = %d, want 2", got)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if err := b.acquireTokens(waitCtx, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ожидалась context.DeadlineExceeded, получено %v", err)
	}
	if got := b.usedTokens(); got != 2 {
		t.Fatalf("после неудачного acquire used = %d, want 2", got)
	}
	b.release(2)
	if got := b.usedTokens(); got != 0 {
		t.Fatalf("после release used = %d, want 0", got)
	}
}

func TestMemoryBudgetPartialAcquireReleasedOnCancel(t *testing.T) {
	unit := int64(64 << 10)
	b := newMemoryBudget(2*unit, unit)
	if err := b.acquireTokens(context.Background(), 1); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	waitCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := b.acquireTokens(waitCtx, 2); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ожидалась context.DeadlineExceeded, получено %v", err)
	}
	if got := b.usedTokens(); got != 1 {
		t.Fatalf("частично захваченные токены не освобождены: used = %d, want 1", got)
	}
	b.release(1)
}
