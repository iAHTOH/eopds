package fb2

import (
	"strings"
	"testing"
)

func TestParseAnnotationNested(t *testing.T) {
	// Аннотация с вложенными <p>, <emphasis>, <empty-line/> — реальная структура FB2.
	const doc = `<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
 <description>
  <title-info>
   <genre>sf</genre>
   <author><first-name>Иван</first-name><last-name>Петров</last-name></author>
   <book-title>Тестовая книга</book-title>
   <annotation>
    <p>Первый абзац <emphasis>с выделением</emphasis>.</p>
    <empty-line/>
    <p>Второй абзац.</p>
   </annotation>
   <lang>ru</lang>
  </title-info>
 </description>
 <body><section><p>Текст книги, который не должен попасть в аннотацию.</p></section></body>
</FictionBook>`

	bd, err := Parse(strings.NewReader(doc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	ann := bd.Annotation
	if !strings.Contains(ann, "Первый абзац") {
		t.Errorf("annotation missing first paragraph: %q", ann)
	}
	if !strings.Contains(ann, "с выделением") {
		t.Errorf("annotation missing emphasis text: %q", ann)
	}
	if !strings.Contains(ann, "Второй абзац") {
		t.Errorf("annotation missing second paragraph: %q", ann)
	}
	if strings.Contains(ann, "не должен попасть") {
		t.Errorf("annotation leaked body text: %q", ann)
	}
	if bd.Title != "Тестовая книга" {
		t.Errorf("title = %q", bd.Title)
	}
	if len(bd.Authors) != 1 || bd.Authors[0] != "Иван Петров" {
		t.Errorf("authors = %v", bd.Authors)
	}
}

// TestParseTranslator — переводчик из document-info и ранний выход.
//
// <document-info> идёт в FB2 ПОСЛЕ <title-info>, но ВНУТРИ <description>,
// а парсер выходит по закрытии <description>, не читая тело книги. Значит
// переводчик достаётся бесплатно: ни одного лишнего байта файла.
// Тест заодно фиксирует этот порядок — если кто-то перенастроит ранний
// выход на </title-info>, переводчик молча пропадёт.
func TestParseTranslator(t *testing.T) {
	src := `<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
<description>
  <title-info>
    <genre>sf</genre>
    <author><first-name>Дэн</first-name><last-name>Симмонс</last-name></author>
    <book-title>Гиперион</book-title>
    <lang>ru</lang>
  </title-info>
  <document-info>
    <author><first-name>Дэн</first-name><last-name>Симмонс</last-name></author>
    <translator>
      <first-name>Ольга</first-name>
      <middle-name>Петровна</middle-name>
      <last-name>Иванова</last-name>
    </translator>
    <date value="2015-02-03">2015</date>
  </document-info>
</description>
<body><section><p>Тело книги, которое не должно повлиять на разбор.</p></section></body>
</FictionBook>`

	d, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if d.Translator != "Ольга Иванова" {
		t.Errorf("Translator = %q, want %q", d.Translator, "Ольга Иванова")
	}
	// Автор книги должен остаться автором книги, а не переводчиком.
	if len(d.Authors) != 1 || d.Authors[0] != "Дэн Симмонс" {
		t.Errorf("Authors = %v, want [Дэн Симмонс]", d.Authors)
	}
}

// TestParseWithoutTranslator — у книги без <translator> поле остаётся пустым.
func TestParseWithoutTranslator(t *testing.T) {
	src := `<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
<description><title-info>
  <author><first-name>Иван</first-name><last-name>Петров</last-name></author>
  <book-title>Книга</book-title>
</title-info></description>
<body><section><p>Текст.</p></section></body>
</FictionBook>`
	d, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if d.Translator != "" {
		t.Errorf("Translator = %q, want пусто", d.Translator)
	}
}
