package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/iAHTOH/eopds/internal/platform/config"
)

// newLibTestStore открывает SQLite-хранилище с корнем коллекции в libDir.
func newLibTestStore(t *testing.T, libDir string) Store {
	t.Helper()
	cfg := config.Config{
		DBType:    config.DBSQLite,
		DBPath:    "file::memory:?cache=shared&libtranslator=" + t.Name(),
		ConfigDir: t.TempDir(),
		ScanPaths: []string{libDir},
		RootLib:   libDir,
	}
	st, err := Open(context.Background(), cfg, nopLogger{})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

const fb2WithTranslator = `<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
<description>
  <title-info>
    <author><first-name>Дэн</first-name><last-name>Симмонс</last-name></author>
    <book-title>Гиперион</book-title>
    <lang>ru</lang>
  </title-info>
  <document-info>
    <translator><first-name>Ольга</first-name><last-name>Иванова</last-name></translator>
  </document-info>
</description>
<body><section><p>Текст книги.</p></section></body>
</FictionBook>`

const fb2WithoutTranslator = `<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://gribuser.ru/xml/fictionbook/2.0">
<description>
  <title-info>
    <author><first-name>Иван</first-name><last-name>Петров</last-name></author>
    <book-title>Без перевода</book-title>
  </title-info>
</description>
<body><section><p>Текст.</p></section></body>
</FictionBook>`

// writeBook кладёт файл книги в каталог коллекции.
func writeBook(t *testing.T, libDir, name, content string) {
	t.Helper()
	dir := filepath.Join(libDir, "lib")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatalf("write book: %v", err)
	}
}

// importOne импортирует одну книгу из каталога lib и возвращает её id.
func importOne(t *testing.T, st Store, name, title string) int64 {
	t.Helper()
	res, err := st.ImportBook(context.Background(), IngestBook{
		RelPath:  "lib",
		BookPath: "lib",
		Filename: name,
		Format:   "fb2",
		Title:    title,
	})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	return res.BookID
}

// TestLazyTranslatorFilledOnFirstOpen — переводчик дочитывается при первом
// открытии книги (обращение за обложкой) и сохраняется в БД.
func TestLazyTranslatorFilledOnFirstOpen(t *testing.T) {
	libDir := t.TempDir()
	writeBook(t, libDir, "gip.fb2", fb2WithTranslator)
	st := newLibTestStore(t, libDir)
	ctx := context.Background()
	id := importOne(t, st, "gip.fb2", "Гиперион")

	// До первого открытия поле не заполнено.
	b, err := st.GetBook(ctx, id)
	if err != nil {
		t.Fatalf("get book: %v", err)
	}
	if b.TranslatorLoaded {
		t.Fatalf("переводчик не должен быть заполнен до открытия книги")
	}

	// Запросили обложку — заодно дочитали метаданные.
	if _, err := st.BookCover(ctx, id); err != nil {
		t.Logf("обложка недоступна (ожидаемо, её нет в файле): %v", err)
	}

	b2, err := st.GetBook(ctx, id)
	if err != nil {
		t.Fatalf("get book 2: %v", err)
	}
	if !b2.TranslatorLoaded {
		t.Fatalf("переводчик должен быть отмечен прочитанным")
	}
	if b2.Translator != "Ольга Иванова" {
		t.Errorf("Translator = %q, want %q", b2.Translator, "Ольга Иванова")
	}
}

// TestLazyTranslatorEmptyIsStored — книга без переводчика записывается
// пустой строкой, то есть «посмотрели»: повторно файл не читается.
func TestLazyTranslatorEmptyIsStored(t *testing.T) {
	libDir := t.TempDir()
	writeBook(t, libDir, "plain.fb2", fb2WithoutTranslator)
	st := newLibTestStore(t, libDir)
	ctx := context.Background()
	id := importOne(t, st, "plain.fb2", "Без перевода")

	_, _ = st.BookCover(ctx, id)

	b, err := st.GetBook(ctx, id)
	if err != nil {
		t.Fatalf("get book: %v", err)
	}
	if !b.TranslatorLoaded {
		t.Fatalf("пустой результат тоже должен считаться прочитанным")
	}
	if b.Translator != "" {
		t.Errorf("Translator = %q, want пусто", b.Translator)
	}

	// Раз в БД не NULL, второй проход файла не нужен.
	var nulls int
	if err := st.(*DBStore).db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM books WHERE id = ? AND translator IS NULL", id).Scan(&nulls); err != nil {
		t.Fatalf("query: %v", err)
	}
	if nulls != 0 {
		t.Errorf("после чтения translator должен быть не NULL, NULL-строк: %d", nulls)
	}
}
