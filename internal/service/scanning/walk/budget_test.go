package walk

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"
)

func TestReadZipEntryRejectsOversizedHeader(t *testing.T) {
	f := &zip.File{FileHeader: zip.FileHeader{UncompressedSize64: maxZipEntry + 1}}
	if _, _, err := readZipEntry(context.Background(), f); err == nil {
		t.Fatal("ожидалась ошибка для записи сверх лимита размера")
	}
}

func TestLargeFB2MetadataKeepsReadErrors(t *testing.T) {
	// После <FictionBook> парсер допускает неполный XML, но ошибка чтения
	// не должна превращать оборванный заголовок в успешный импорт.
	const start = `<FictionBook><description><title-info><book-title>Атлас</book-title>`
	for _, cause := range []error{io.ErrUnexpectedEOF, zip.ErrChecksum, context.Canceled} {
		src := io.MultiReader(strings.NewReader(start), iotest.ErrReader(cause))
		if _, err := readLargeFB2Metadata(t.Context(), src); !errors.Is(err, cause) {
			t.Errorf("ожидалась ошибка %v, получено %v", cause, err)
		}
	}
	if got := zipReadBudget.usedTokens(); got != 0 {
		t.Fatalf("после ошибок занято %d токенов", got)
	}
}

func TestLargeFB2MetadataStopsAtLimit(t *testing.T) {
	src := strings.NewReader(`<FictionBook><description>` + strings.Repeat(" ", 3<<20) + `</description></FictionBook>`)
	if _, err := readLargeFB2Metadata(t.Context(), src); err == nil {
		t.Fatal("незавершённое описание принято за полное")
	}
	if read := src.Size() - int64(src.Len()); read > 2<<20 {
		t.Fatalf("прочитано %d байт, лимит заголовка 2 МиБ", read)
	}
	if got := zipReadBudget.usedTokens(); got != 0 {
		t.Fatalf("после превышения лимита занято %d токенов", got)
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

// Четыре воркера читают записи больше 32 МиБ при общем бюджете 128 МиБ.
// Старый рост буфера с удержанием уже занятых токенов приводил к взаимной
// блокировке (4×512 токенов + запрос на рост); атомарный резерв запасает
// полный объём заранее, поэтому читатели завершаются и бюджет освобождён.
func TestReadZipEntryConcurrentLargeEntriesDoNotDeadlock(t *testing.T) {
	const size = 32<<20 + 1
	root := t.TempDir()
	payload := make([]byte, size)
	readers := make([]*zip.ReadCloser, 4)
	for i := range readers {
		zipPath := filepath.Join(root, fmt.Sprintf("book-%d.zip", i))
		f, err := os.Create(zipPath)
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(f)
		w, err := zw.CreateHeader(&zip.FileHeader{Name: "book.fb2", Method: zip.Deflate})
		if err != nil {
			f.Close()
			t.Fatal(err)
		}
		if _, err := w.Write(payload); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		zr, err := zip.OpenReader(zipPath)
		if err != nil {
			t.Fatal(err)
		}
		readers[i] = zr
		defer zr.Close()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	start := make(chan struct{})
	errCh := make(chan error, len(readers))
	var wg sync.WaitGroup
	for i, zr := range readers {
		wg.Add(1)
		go func(i int, zr *zip.ReadCloser) {
			defer wg.Done()
			<-start
			data, tokens, err := readZipEntry(ctx, zr.File[0])
			if err != nil {
				errCh <- fmt.Errorf("worker %d: %w", i, err)
				return
			}
			if len(data) != size {
				errCh <- fmt.Errorf("worker %d: размер = %d, want %d", i, len(data), size)
				return
			}
			// Немного удерживаем токены, чтобы все воркеры гарантированно
			// столкнулись с ограничением общего бюджета.
			time.Sleep(30 * time.Millisecond)
			zipReadBudget.release(tokens)
			errCh <- nil
		}(i, zr)
	}
	close(start)
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		cancel()
		t.Fatal("читатели записей >32 МиБ зависли: возможна взаимная блокировка бюджета")
	}
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Error(err)
		}
	}
	if got := zipReadBudget.usedTokens(); got != 0 {
		t.Fatalf("после чтения бюджет занят: %d токенов", got)
	}
}
