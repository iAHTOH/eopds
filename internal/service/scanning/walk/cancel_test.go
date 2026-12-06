package walk

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/events/emit"
	"github.com/iAHTOH/eopds/internal/platform/logx"
)

// TestRunStopsOnCancel — отмена контекста прекращает обход: Run возвращается
// за разумное время, не перебирая весь корень.
func TestRunStopsOnCancel(t *testing.T) {
	root := t.TempDir()
	// Много мелких файлов (не книг), чтобы обход был не мгновенным.
	for i := 0; i < 2000; i++ {
		dir := filepath.Join(root, "d", string(rune('a'+i%26)))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "x.dat"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // отменён ДО старта: Run должен выйти почти сразу

	pr, pw := io.Pipe()
	opts := Options{
		Ctx:     ctx,
		Root:    root,
		Workers: 2,
		Zip:     true,
		Exts:    []string{".fb2"},
		Logger:  logx.New(logx.LevelInfo),
		Emitter: emit.New(pw),
	}

	done := make(chan struct{})
	go func() { Run(opts); close(done) }()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("Run не завершился после отмены контекста")
	}
	_ = pw.Close()
	go func() { _, _ = io.Copy(io.Discard, pr) }()
}
