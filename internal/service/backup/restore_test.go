package backup

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/alexmullins/zip"
)

// Восстановление возвращает книги в пустую библиотеку: файлы, метаданные
// и ключи содержимого. Повторный запуск ничего не дублирует.
func TestRestoreIntoEmptyLibrary(t *testing.T) {
	ctx := context.Background()
	srcRoot := t.TempDir()
	src := newStore(t, srcRoot)
	dir := t.TempDir()
	texts := map[string]string{
		"k1:aaa": "<FictionBook>первая</FictionBook>",
		"k1:bbb": "<FictionBook>вторая</FictionBook>",
	}
	for key, text := range texts {
		addBook(t, src, srcRoot, key, key+".fb2", key, text)
	}
	if _, err := Run(ctx, src, Options{Dir: dir, VolumeBooks: 1}); err != nil {
		t.Fatal(err)
	}

	dstRoot := t.TempDir()
	dst := newStore(t, dstRoot)
	res, err := Restore(ctx, dst, RestoreOptions{Dir: dir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Restored != 2 || res.Skipped != 0 || len(res.Failures) != 0 {
		t.Fatalf("итог восстановления: %+v", res)
	}
	owners, err := dst.ContentKeyOwners(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(owners) != 2 {
		t.Fatalf("в библиотеке %d книг с ключом, ожидалось 2", len(owners))
	}
	for key, text := range texts {
		id, ok := owners[key]
		if !ok {
			t.Fatalf("книга %s не восстановлена", key)
		}
		book, err := dst.GetBook(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if book.Title != "Книга "+key || len(book.Authors) != 1 || book.Authors[0].Name != "Автор" || len(book.Genres) != 1 {
			t.Errorf("метаданные книги %s: %+v", key, book)
		}
		data, err := os.ReadFile(filepath.Join(dstRoot, restoredDir, key+".fb2"))
		if err != nil {
			t.Fatalf("файл книги %s: %v", key, err)
		}
		if string(data) != text {
			t.Errorf("содержимое книги %s не совпало", key)
		}
	}
	// Повторное восстановление: всё уже на месте.
	res, err = Restore(ctx, dst, RestoreOptions{Dir: dir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Restored != 0 || res.Skipped != 2 {
		t.Errorf("повторное восстановление: %+v", res)
	}
}

// Восстановление только метаданных: записи каталога есть, файлов нет.
func TestRestoreMetadataOnly(t *testing.T) {
	ctx := context.Background()
	srcRoot := t.TempDir()
	src := newStore(t, srcRoot)
	dir := t.TempDir()
	addBook(t, src, srcRoot, "a", "a.fb2", "k1:aaa", "<FictionBook>только запись</FictionBook>")
	if _, err := Run(ctx, src, Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	dstRoot := t.TempDir()
	dst := newStore(t, dstRoot)
	res, err := Restore(ctx, dst, RestoreOptions{Dir: dir, MetadataOnly: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Metadata != 1 || res.Restored != 0 {
		t.Fatalf("итог: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(dstRoot, restoredDir)); !os.IsNotExist(err) {
		t.Errorf("при восстановлении только метаданных файлы не должны создаваться")
	}
	owners, err := dst.ContentKeyOwners(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := owners["k1:aaa"]; !ok {
		t.Error("запись каталога не восстановлена")
	}
}

// Испорченный архив: книга с несовпавшей суммой в библиотеку не попадает.
func TestRestoreSkipsCorruptedEntry(t *testing.T) {
	ctx := context.Background()
	srcRoot := t.TempDir()
	src := newStore(t, srcRoot)
	dir := t.TempDir()
	addBook(t, src, srcRoot, "a", "a.fb2", "k1:aaa", "<FictionBook>целая</FictionBook>")
	if _, err := Run(ctx, src, Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	// Подменяем контрольную сумму в описании тома нельзя (паспорт внутри
	// архива), поэтому проверяем сам механизм: испортим файл в архиве.
	zipPath := filepath.Join(dir, "books-0001.zip")
	data, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := openZipForTest(zipPath)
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
	dstRoot := t.TempDir()
	dst := newStore(t, dstRoot)
	res, err := Restore(ctx, dst, RestoreOptions{Dir: dir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Restored != 0 || len(res.Failures) == 0 {
		t.Fatalf("битая книга попала в библиотеку: %+v", res)
	}
	if owners, _ := dst.ContentKeyOwners(ctx); len(owners) != 0 {
		t.Errorf("в библиотеке %d книг, ожидалось 0", len(owners))
	}
}

// openZipForTest открывает архив для теста порчи.
func openZipForTest(path string) (*zip.ReadCloser, error) {
	return zip.OpenReader(path)
}
