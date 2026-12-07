package walk

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/iAHTOH/eopds/internal/events/emit"
	meta "github.com/iAHTOH/eopds/internal/media/metadata"
	"github.com/iAHTOH/eopds/internal/platform/logx"
)

// collectRecords прогоняет скан и возвращает записи потока.
func collectRecords(t *testing.T, opts Options) []meta.Record {
	t.Helper()
	var buf bytes.Buffer
	em := emit.New(&buf)
	opts.Emitter = em
	opts.Logger = logx.Nil()
	Run(opts)
	if err := em.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}
	var out []meta.Record
	for _, line := range bytes.Split(buf.Bytes(), []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var r meta.Record
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatalf("разбор строки потока: %v (%s)", err, line)
		}
		out = append(out, r)
	}
	return out
}

// TestScanTimingsReported — в итоговой статистике есть разбивка времени.
//
// Тест не проверяет конкретные значения (они зависят от машины), а следит
// за тем, чтобы замеры не превратились в нули: иначе диагностика
// производительности станет бесполезной и никто этого не заметит.
func TestScanTimingsReported(t *testing.T) {
	root := t.TempDir()
	fb2 := `<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
<description><title-info><book-title>Книга</book-title></title-info></description>
<body><section><p>Текст.</p></section></body></FictionBook>`

	if err := os.WriteFile(filepath.Join(root, "one.fb2"), []byte(fb2), 0o644); err != nil {
		t.Fatal(err)
	}
	// Архив с двумя книгами — чтобы сработали замеры ZIP.
	zf, err := os.Create(filepath.Join(root, "pack.zip"))
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	for _, name := range []string{"a.fb2", "b.fb2"} {
		w, cerr := zw.Create(name)
		if cerr != nil {
			t.Fatalf("zip create: %v", cerr)
		}
		if _, werr := w.Write([]byte(fb2)); werr != nil {
			t.Fatalf("zip write: %v", werr)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zf.Close(); err != nil {
		t.Fatal(err)
	}

	recs := collectRecords(t, Options{
		Root:    root,
		Workers: 2,
		Zip:     true,
		Exts:    []string{".fb2"},
	})

	var stats *meta.Record
	for i := range recs {
		if recs[i].Kind == meta.KindStats {
			stats = &recs[i]
		}
	}
	if stats == nil {
		t.Fatal("нет записи KindStats")
	}
	if stats.BooksParsed != 3 {
		t.Fatalf("parsed = %d, ожидалось 3 (1 файл + 2 в ZIP)", stats.BooksParsed)
	}
	// У любого разбора есть ненулевое время; допускаем 0 только теоретически
	// при крайне грубом таймере, поэтому проверяем суммарный факт.
	if stats.ZipOpenMS <= 0 {
		t.Errorf("zip_open_ms = %v, ожидалось > 0", stats.ZipOpenMS)
	}
	if stats.ZipParseMS <= 0 {
		t.Errorf("zip_parse_ms = %v, ожидалось > 0", stats.ZipParseMS)
	}
	if stats.FileParseMS <= 0 {
		t.Errorf("file_parse_ms = %v, ожидалось > 0", stats.FileParseMS)
	}
	if stats.EmitMS <= 0 {
		t.Errorf("emit_ms = %v, ожидалось > 0", stats.EmitMS)
	}
}
