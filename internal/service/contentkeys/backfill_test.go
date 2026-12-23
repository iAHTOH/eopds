package contentkeys

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/store"
)

type nopLogger struct{}

func (nopLogger) Infof(module, format string, args ...any)  {}
func (nopLogger) Debugf(module, format string, args ...any) {}

func newStore(t *testing.T, root string) store.Store {
	t.Helper()
	cfg := config.Config{DBType: config.DBSQLite,
		DBPath: "file:ckfill" + filepath.Base(t.TempDir()) + "?mode=memory&cache=shared", RootLib: root}
	st, err := store.Open(context.Background(), cfg, nopLogger{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// Run досчитывает ключи и завершается, даже если часть файлов недоступна.
func TestRunFillsKeysAndStops(t *testing.T) {
	root := t.TempDir()
	st := newStore(t, root)
	ctx := context.Background()

	if err := os.MkdirAll(filepath.Join(root, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	text := []byte("<FictionBook>книга</FictionBook>")
	if err := os.WriteFile(filepath.Join(root, "a", "one.fb2"), text, 0o644); err != nil {
		t.Fatal(err)
	}
	books := []store.IngestBook{
		{RelPath: "a", BookPath: "a", Filename: "one.fb2", Format: "fb2", Size: int64(len(text)), Title: "One"},
		// Файла нет на диске: ключ посчитать не получится.
		{RelPath: "b", BookPath: "b", Filename: "gone.fb2", Format: "fb2", Size: 10, Title: "Gone"},
	}
	for _, b := range books {
		if _, err := st.ImportBook(ctx, b); err != nil {
			t.Fatal(err)
		}
	}

	stats, err := Run(ctx, st, Options{Batch: 10, Pause: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if stats.Keyed != 1 || stats.Missing < 1 {
		t.Fatalf("итог: %+v", stats)
	}
	pending, err := st.ContentKeysPending(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pending != 1 {
		t.Errorf("без ключа осталось %d книг, ожидалась 1 (файл недоступен)", pending)
	}
}
