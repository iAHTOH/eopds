package store

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fb2WithAnnotation — FB2, у которого аннотация есть в <title-info>,
// а переводчика нет. Используется для проверки ленивого дозаполнения.
const fb2WithAnnotation = `<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
<description>
  <title-info>
    <author><first-name>Аркадий</first-name><last-name>Стругацкий</last-name></author>
    <book-title>Трудно быть богом</book-title>
    <annotation>
      <p>Первый абзац аннотации.</p>
      <empty-line/>
      <p>Второй абзац аннотации.</p>
    </annotation>
    <lang>ru</lang>
  </title-info>
</description>
<body><section><p>Текст книги, который разбор не читает.</p></section></body>
</FictionBook>`

// fb2WithoutAnnotation — FB2 без <annotation>: пустая аннотация здесь значима
// (книга её не имеет), и повторно читать файл незачем.
const fb2WithoutAnnotation = `<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
<description>
  <title-info>
    <author><first-name>Иван</first-name><last-name>Петров</last-name></author>
    <book-title>Совсем без аннотации</book-title>
    <lang>ru</lang>
  </title-info>
</description>
<body><section><p>Текст.</p></section></body>
</FictionBook>`

// annotationLoadedFlag читает флаг annotation_loaded прямо из БД.
// Возвращает (значение, признак NULL).
func annotationLoadedFlag(t *testing.T, st Store, id int64) (int64, bool) {
	t.Helper()
	var v any
	q := "SELECT annotation_loaded FROM books WHERE id = " + st.(*DBStore).ph(1)
	if err := st.(*DBStore).db.QueryRowContext(context.Background(), q, id).Scan(&v); err != nil {
		t.Fatalf("query annotation_loaded: %v", err)
	}
	if v == nil {
		return 0, true
	}
	switch n := v.(type) {
	case int64:
		return n, false
	case []byte:
		// SQLite может вернуть значение как текст ("1").
		var out int64
		for _, c := range string(n) {
			out = out*10 + int64(c-'0')
		}
		return out, false
	default:
		t.Fatalf("неожиданный тип annotation_loaded: %T", v)
		return 0, true
	}
}

// TestLazyAnnotationFilledOnFirstOpen — до открытия книги аннотация пуста
// и флаг не выставлен; после первого обращения за обложкой аннотация
// дочитывается из файла и флаг выставляется.
func TestLazyAnnotationFilledOnFirstOpen(t *testing.T) {
	libDir := t.TempDir()
	writeBook(t, libDir, "god.fb2", fb2WithAnnotation)
	st := newLibTestStore(t, libDir)
	ctx := context.Background()
	id := importOne(t, st, "god.fb2", "Трудно быть богом")

	// До открытия: аннотации нет, флаг NULL ("файл не читали").
	b, err := st.GetBook(ctx, id)
	if err != nil {
		t.Fatalf("get book: %v", err)
	}
	if b.AnnotationLoaded {
		t.Fatal("аннотация не должна считаться прочитанной до открытия книги")
	}
	if _, isNull := annotationLoadedFlag(t, st, id); !isNull {
		t.Fatal("annotation_loaded до открытия книги должен быть NULL")
	}

	// Открытие книги (запрос обложки) дозаполняет аннотацию.
	if _, err := st.BookCover(ctx, id); err != nil {
		t.Logf("обложки нет (ожидаемо): %v", err)
	}

	b2, err := st.GetBook(ctx, id)
	if err != nil {
		t.Fatalf("get book 2: %v", err)
	}
	if !b2.AnnotationLoaded {
		t.Fatal("после открытия книги флаг annotation_loaded должен быть выставлен")
	}
	if b2.Annotation == "" {
		t.Fatal("аннотация должна появиться из файла")
	}
	// Разбор берёт только <description>, поэтому тело книги в аннотацию
	// попасть не может.
	if strings.Contains(b2.Annotation, "Текст книги") {
		t.Errorf("в аннотацию попало тело книги: %q", b2.Annotation)
	}
	if !strings.Contains(b2.Annotation, "Первый абзац аннотации") || !strings.Contains(b2.Annotation, "Второй абзац аннотации") {
		t.Errorf("аннотация заполнена не полностью: %q", b2.Annotation)
	}
}

// TestLazyAnnotationEmptyIsStored — книга без аннотации помечается прочитанной
// (флаг = 1), чтобы её не перечитывать при каждом показе карточки.
func TestLazyAnnotationEmptyIsStored(t *testing.T) {
	libDir := t.TempDir()
	writeBook(t, libDir, "none.fb2", fb2WithoutAnnotation)
	st := newLibTestStore(t, libDir)
	ctx := context.Background()
	id := importOne(t, st, "none.fb2", "Совсем без аннотации")

	if _, err := st.BookCover(ctx, id); err != nil {
		t.Logf("обложки нет (ожидаемо): %v", err)
	}

	v, isNull := annotationLoadedFlag(t, st, id)
	if isNull {
		t.Fatal("флаг должен быть выставлен: файл читали, аннотации в нём нет")
	}
	if v != 1 {
		t.Fatalf("annotation_loaded = %d, want 1", v)
	}
	b, err := st.GetBook(ctx, id)
	if err != nil {
		t.Fatalf("get book: %v", err)
	}
	if b.Annotation != "" {
		t.Errorf("аннотация должна остаться пустой, получено %q", b.Annotation)
	}
}

// TestBookMetaNotOverwrittenByPartialFill — если файл дочитывается ради
// одного поля, другое не должно затираться существующим значением.
//
// Сценарий: аннотация уже есть в БД (файловый скан), а переводчик ещё нет.
// Дозаполнение переводчика не должно стереть аннотацию.
func TestBookMetaNotOverwrittenByPartialFill(t *testing.T) {
	const withBoth = `<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
<description>
  <title-info>
    <book-title>Полная книга</book-title>
    <annotation><p>Аннотация из файла.</p></annotation>
  </title-info>
  <document-info>
    <translator><first-name>Пётр</first-name><last-name>Сидоров</last-name></translator>
  </document-info>
</description>
<body><section><p>Текст.</p></section></body>
</FictionBook>`

	libDir := t.TempDir()
	writeBook(t, libDir, "both.fb2", withBoth)
	st := newLibTestStore(t, libDir)
	ctx := context.Background()
	id := importOne(t, st, "both.fb2", "Полная книга")

	// Эмулируем книгу из файлового скана: аннотация есть, флаг выставлен.
	if err := st.(*DBStore).SaveBookAnnotation(ctx, id, "Аннотация из скана"); err != nil {
		t.Fatalf("seed annotation: %v", err)
	}

	// Открытие книги: переводчик ещё не читали, аннотация уже есть.
	if _, err := st.BookCover(ctx, id); err != nil {
		t.Logf("обложки нет (ожидаемо): %v", err)
	}

	b, err := st.GetBook(ctx, id)
	if err != nil {
		t.Fatalf("get book: %v", err)
	}
	if b.Translator != "Пётр Сидоров" {
		t.Errorf("переводчик не заполнен: %q", b.Translator)
	}
	if b.Annotation != "Аннотация из скана" {
		t.Errorf("аннотация затёрта при дозаполнении переводчика: %q", b.Annotation)
	}
}

func TestBookCoverAndMetadataFromZip(t *testing.T) {
	libDir := t.TempDir()
	const archive = "books.zip"
	const filename = "nested/source.fb2"
	file, err := os.Create(filepath.Join(libDir, archive))
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(file)
	entry, err := z.Create(filename)
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.Replace(fb2WithAnnotation, "</title-info>", `<coverpage><image href="#cover"/></coverpage></title-info>`, 1)
	doc = strings.Replace(doc, "</FictionBook>", `<binary id="cover" content-type="image/gif">YWJj</binary></FictionBook>`, 1)
	if _, err := entry.Write([]byte(doc)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	st := newLibTestStore(t, libDir)
	ctx := t.Context()
	result, err := st.ImportBook(ctx, IngestBook{RelPath: ".", BookPath: archive, Filename: filename, Format: "fb2", Title: "Трудно быть богом"})
	if err != nil {
		t.Fatal(err)
	}
	cover, err := st.BookCover(ctx, result.BookID)
	if err != nil || cover.ContentType != "image/gif" || string(cover.Data) != "abc" {
		t.Fatalf("cover=%+v, err=%v", cover, err)
	}
	book, err := st.GetBook(ctx, result.BookID)
	if err != nil || !book.AnnotationLoaded || !book.TranslatorLoaded || !strings.Contains(book.Annotation, "Второй абзац") {
		t.Fatalf("book=%+v, err=%v", book, err)
	}
}
