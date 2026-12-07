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
	// Архив определяется именем .inp-файла (x.inp -> x.zip), а не LIBID/FILE:
	// именно так называются ZIP в библиотеке Flibusta.
	if r.BookPath != "lib/fb2/x.zip" {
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

// TestRunSkipsDeleted — книги с DEL=1 в индексе не импортируются.
//
// У Flibusta таких ~16% (114 214 из 713 703 строк индекса): это записи,
// удалённые из библиотеки, но остающиеся в индексе. Без фильтра каталог
// наполнялся книгами, которых физически нет.
func TestRunSkipsDeleted(t *testing.T) {
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "lib.inpx"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("x.inp")
	sep := string(rune(0x04))
	mk := func(del string) string {
		return strings.Join([]string{
			"Автор,И:", "sf:", "Книга", "", "2", "42", "1234", "42", del,
			"fb2", "2020-01-01", "ru", "4", "",
		}, sep) + "\r\n"
	}
	if _, err := io.WriteString(w, mk("0")+mk("1")+mk("0")); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = zw.Close()
	_ = f.Close()

	var books []meta.Record
	res, err := Run(context.Background(), Options{
		Root: dir,
		Emit: func(r meta.Record) {
			if r.Kind == meta.KindBook {
				books = append(books, r)
			}
		},
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.BooksTotal != 3 {
		t.Fatalf("BooksTotal = %d, want 3", res.BooksTotal)
	}
	if res.BooksDeleted != 1 {
		t.Fatalf("BooksDeleted = %d, want 1", res.BooksDeleted)
	}
	if res.BooksDone != 2 {
		t.Fatalf("BooksDone = %d, want 2 (удалённая пропущена)", res.BooksDone)
	}
	if len(books) != 2 {
		t.Fatalf("импортировано %d книг, want 2", len(books))
	}
}

// TestRunImportsRestrictedWithoutLiveCopy — двухпроходный режим.
//
// Запись DEL=1 без живой копии (название + автор + размер) считается
// изъятой из публичного каталога книгой: импортируется с Restricted=true.
// Запись DEL=1, у которой есть живая копия с тем же размером файла, —
// дубль, и не импортируется.
func TestRunImportsRestrictedWithoutLiveCopy(t *testing.T) {
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "lib.inpx"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("x.inp")
	sep := string(rune(0x04))
	// title, size, del
	mk := func(title, size, del string) string {
		return strings.Join([]string{
			"Автор,И:", "sf:", title, "", "2", "42", size, "42", del,
			"fb2", "2020-01-01", "ru", "4", "",
		}, sep) + "\r\n"
	}
	lines := mk("Живая", "500", "0") + // живая книга
		mk("Живая", "500", "1") + // её точный дубль -> пропустить
		mk("Изъятая", "900", "1") + // изъятая, копии нет -> импорт с пометкой
		mk("Другой перевод", "700", "1") // тот же автор, другой размер -> импорт
	if _, err := io.WriteString(w, lines); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = zw.Close()
	_ = f.Close()

	var books []meta.Record
	res, err := Run(context.Background(), Options{
		Root:             dir,
		ImportRestricted: true,
		Emit: func(r meta.Record) {
			if r.Kind == meta.KindBook {
				books = append(books, r)
			}
		},
	})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.BooksRestricted != 2 {
		t.Fatalf("BooksRestricted = %d, want 2", res.BooksRestricted)
	}
	if res.BooksDeleted != 1 {
		t.Fatalf("BooksDeleted = %d, want 1 (только точный дубль)", res.BooksDeleted)
	}
	if len(books) != 3 {
		t.Fatalf("импортировано %d книг, want 3", len(books))
	}
	// BooksTotal на первом проходе считается один раз, не удваивается.
	if res.BooksTotal != 4 {
		t.Fatalf("BooksTotal = %d, want 4", res.BooksTotal)
	}

	byTitle := map[string]meta.Record{}
	for _, b := range books {
		byTitle[b.Title] = b
	}
	if _, ok := byTitle["Живая"]; !ok {
		t.Error("живая книга должна быть импортирована")
	}
	if b, ok := byTitle["Изъятая"]; !ok || !b.Restricted {
		t.Errorf("изъятая книга должна быть импортирована с Restricted=true, got %+v", b)
	}
	if b, ok := byTitle["Другой перевод"]; !ok || !b.Restricted {
		t.Errorf("другой перевод должен остаться, got %+v", b)
	}
}
