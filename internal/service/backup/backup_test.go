package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alexmullins/zip"

	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/store"
)

type nopLogger struct{}

func (nopLogger) Infof(module, format string, args ...any)  {}
func (nopLogger) Debugf(module, format string, args ...any) {}

func newStore(t *testing.T, root string) store.Store {
	t.Helper()
	cfg := config.Config{DBType: config.DBSQLite,
		DBPath: "file:bk" + filepath.Base(t.TempDir()) + "?mode=memory&cache=shared", RootLib: root}
	st, err := store.Open(context.Background(), cfg, nopLogger{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// addBook кладёт файл книги в библиотеку и импортирует его с ключом.
func addBook(t *testing.T, st store.Store, root, dir, name, key, text string) int64 {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, dir, name), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := st.ImportBook(context.Background(), store.IngestBook{
		RelPath: dir, BookPath: dir, Filename: name, Format: "fb2",
		Size: int64(len(text)), Title: "Книга " + key, ContentKey: key,
		Authors: []string{"Автор"}, Genres: []string{"sf"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return res.BookID
}

func TestRunCreatesVolumes(t *testing.T) {
	root := t.TempDir()
	st := newStore(t, root)
	dir := filepath.Join(t.TempDir(), "bak")
	texts := map[string]string{
		"k1:aaa": "<FictionBook>первая</FictionBook>",
		"k1:bbb": "<FictionBook>вторая</FictionBook>",
		"k1:ccc": "<FictionBook>третья</FictionBook>",
	}
	for key, text := range texts {
		addBook(t, st, root, key, key+".fb2", key, text)
	}
	res, err := Run(context.Background(), st, Options{
		Dir: dir, VolumeBooks: 2, Now: time.Date(2027, 1, 2, 3, 0, 0, 0, time.UTC), AppVersion: "0.1.16",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.BooksCopied != 3 || len(res.Volumes) != 2 {
		t.Fatalf("итог: %+v", res)
	}
	if res.Volumes[0].Books != 2 || res.Volumes[1].Books != 1 {
		t.Fatalf("размер томов: %+v", res.Volumes)
	}
	for _, name := range []string{"books-0001.zip", "books-0001.json", "books-0002.zip", "books-0002.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("нет файла %s: %v", name, err)
		}
	}
	// Содержимое первого тома: паспорт и две книги с верными суммами.
	passport, err := readPassport(filepath.Join(dir, "books-0001.zip"), "")
	if err != nil {
		t.Fatal(err)
	}
	if passport.Version != FormatVersion || len(passport.Books) != 2 || passport.AppVersion != "0.1.16" {
		t.Fatalf("паспорт: %+v", passport)
	}
	for _, b := range passport.Books {
		want := texts[b.ContentKey]
		if b.File != booksPrefix+b.ContentKey+".fb2" || b.Size != int64(len(want)) {
			t.Errorf("запись паспорта: %+v", b)
		}
		sum := sha256.Sum256([]byte(want))
		if b.SHA256 != hex.EncodeToString(sum[:]) {
			t.Errorf("сумма %s не совпала", b.ContentKey)
		}
		if b.Title == "" || len(b.Authors) != 1 || b.Authors[0] != "Автор" || len(b.Genres) != 1 {
			t.Errorf("метаданные не попали в паспорт: %+v", b)
		}
	}
	// Описание тома: ключи книг без пароля.
	data, err := os.ReadFile(filepath.Join(dir, "books-0001.json"))
	if err != nil {
		t.Fatal(err)
	}
	var info VolumeInfo
	if err := json.Unmarshal(data, &info); err != nil {
		t.Fatal(err)
	}
	if len(info.Keys) != 2 || info.Books != 2 || info.Archive != "books-0001.zip" || info.ArchiveSize == 0 {
		t.Errorf("описание тома: %+v", info)
	}
	// Проверка целостности чистой копии ничего не находит.
	issues, err := Verify(context.Background(), dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 0 {
		t.Errorf("проверка нашла дефекты: %+v", issues)
	}
}

func TestRunIncrementalCopiesOnlyNew(t *testing.T) {
	root := t.TempDir()
	st := newStore(t, root)
	dir := t.TempDir()
	addBook(t, st, root, "a", "a.fb2", "k1:aaa", "<FictionBook>a</FictionBook>")
	if res, err := Run(context.Background(), st, Options{Dir: dir, Incremental: true}); err != nil || res.BooksCopied != 1 {
		t.Fatalf("первый прогон: %+v, %v", res, err)
	}
	// Повторный прогон: копия уже полная, томов не создаётся.
	if res, err := Run(context.Background(), st, Options{Dir: dir, Incremental: true}); err != nil || res.BooksCopied != 0 || res.BooksSkipped != 1 || len(res.Volumes) != 0 {
		t.Fatalf("повторный прогон: %+v, %v", res, err)
	}
	// Новая книга дописывается в следующий том.
	addBook(t, st, root, "b", "b.fb2", "k1:bbb", "<FictionBook>b</FictionBook>")
	res, err := Run(context.Background(), st, Options{Dir: dir, Incremental: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.BooksCopied != 1 || len(res.Volumes) != 1 || res.Volumes[0].Archive != "books-0002.zip" {
		t.Fatalf("дописывание: %+v", res)
	}
}

func TestRunWithPassword(t *testing.T) {
	root := t.TempDir()
	st := newStore(t, root)
	dir := t.TempDir()
	addBook(t, st, root, "a", "a.fb2", "k1:aaa", "<FictionBook>секрет</FictionBook>")
	if _, err := Run(context.Background(), st, Options{Dir: dir, Password: "pw"}); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(dir, "books-0001.zip")
	// Без пароля паспорт не читается.
	if _, err := readPassport(zipPath, ""); err == nil {
		t.Error("архив с паролем прочитан без пароля")
	}
	// С неверным паролем — тоже.
	if _, err := readPassport(zipPath, "wrong"); err == nil {
		t.Error("архив с паролем прочитан с неверным паролем")
	}
	passport, err := readPassport(zipPath, "pw")
	if err != nil {
		t.Fatal(err)
	}
	if !passport.Encrypted || len(passport.Books) != 1 {
		t.Fatalf("паспорт: %+v", passport)
	}
	// Проверка целостности с паролем проходит без замечаний.
	issues, err := Verify(context.Background(), dir, "pw", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 0 {
		t.Errorf("проверка нашла дефекты: %+v", issues)
	}
	// Проверка без пароля сообщает о проблеме, а не падает.
	issues, err = Verify(context.Background(), dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) == 0 {
		t.Error("проверка без пароля не нашла проблем")
	}
}

func TestVerifyDetectsCorruption(t *testing.T) {
	root := t.TempDir()
	st := newStore(t, root)
	dir := t.TempDir()
	addBook(t, st, root, "a", "a.fb2", "k1:aaa", "<FictionBook>целая</FictionBook>")
	if _, err := Run(context.Background(), st, Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	// Пакет не зашифрован: портим байт в сжатых данных книги.
	zipPath := filepath.Join(dir, "books-0001.zip")
	data, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	offset, err := zr.File[0].DataOffset()
	_ = zr.Close()
	if err != nil {
		t.Fatal(err)
	}
	data[offset+2] ^= 0xff
	if err := os.WriteFile(zipPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	issues, err := Verify(context.Background(), dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) == 0 {
		t.Error("порча архива не обнаружена")
	}
}
