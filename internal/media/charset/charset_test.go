package charset

import (
	"bytes"
	"encoding/xml"
	"io"
	"strings"
	"testing"
	"unicode/utf16"
)

// encodeUTF16 кодирует строку в UTF-16 с BOM в указанном порядке байтов.
func encodeUTF16(s string, bigEndian bool) []byte {
	units := utf16.Encode([]rune(s))
	var out bytes.Buffer
	if bigEndian {
		out.Write([]byte{0xFE, 0xFF})
	} else {
		out.Write([]byte{0xFF, 0xFE})
	}
	for _, u := range units {
		if bigEndian {
			out.WriteByte(byte(u >> 8))
			out.WriteByte(byte(u))
		} else {
			out.WriteByte(byte(u))
			out.WriteByte(byte(u >> 8))
		}
	}
	return out.Bytes()
}

func readAll(t *testing.T, r io.Reader) string {
	t.Helper()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	return string(b)
}

// Физический признак (BOM) важнее объявления кодировки: файлы Flibusta
// лежат в UTF-16, а в декларации может стоять как "utf-16", так и
// ошибочный "UTF-8". Метка из декларации в обоих случаях должна
// приводить к корректному UTF-8.
func TestReaderUTF16ByBOM(t *testing.T) {
	const text = `<?xml version="1.0" encoding="utf-16"?><FictionBook>Привет</FictionBook>`
	for _, be := range []bool{false, true} {
		raw := encodeUTF16(text, be)
		for _, label := range []string{"utf-16", "utf-16le", "utf-16be", "UTF-8"} {
			r, err := Reader(label, bytes.NewReader(raw))
			if err != nil {
				t.Fatalf("Reader(%q): %v", label, err)
			}
			got := readAll(t, r)
			if got != text {
				t.Errorf("label=%q be=%v: получено %q, ожидалось %q", label, be, got, text)
			}
			if strings.ContainsRune(got, 0) {
				t.Errorf("label=%q: в результате остались нулевые байты", label)
			}
		}
	}
}

// Метка utf-16 без BOM: порядок байтов определяем по нулевым байтам
// (в начале XML первым идёт '<', он в старшем или младшем байте).
// Атрибут encoding из объявления снимается намеренно (см. DecodeReader):
// иначе encoding/xml применит свой UTF-16 поверх нашего UTF-8.
func TestReaderUTF16NoBOM(t *testing.T) {
	const text = `<?xml version="1.0" encoding="utf-16"?><FictionBook>Привет</FictionBook>`
	full := encodeUTF16(text, false)
	// отрезаем BOM, оставляя голый LE-поток
	r, err := Reader("utf-16", bytes.NewReader(full[2:]))
	if err != nil {
		t.Fatalf("Reader: %v", err)
	}
	want := `<?xml version="1.0" ?><FictionBook>Привет</FictionBook>`
	if got := readAll(t, r); got != want {
		t.Errorf("LE без BOM: получено %q, ожидалось %q", got, want)
	}

	fullBE := encodeUTF16(text, true)
	r, err = Reader("utf-16", bytes.NewReader(fullBE[2:]))
	if err != nil {
		t.Fatalf("Reader: %v", err)
	}
	if got := readAll(t, r); got != want {
		t.Errorf("BE без BOM: получено %q, ожидалось %q", got, want)
	}
}

// UTF-8 с BOM: BOM срезается, текст остаётся как есть.
func TestReaderUTF8BOM(t *testing.T) {
	const text = `<FictionBook>Привет</FictionBook>`
	raw := append([]byte{0xEF, 0xBB, 0xBF}, []byte(text)...)
	r, err := Reader("utf-8", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("Reader: %v", err)
	}
	if got := readAll(t, r); got != text {
		t.Errorf("получено %q, ожидалось %q", got, text)
	}
}

// cp1251 по-прежнему работает.
func TestReaderCP1251(t *testing.T) {
	raw := []byte{0xCF, 0xF0, 0xE8, 0xE2, 0xE5, 0xF2} // "Привет" в windows-1251
	r, err := Reader("windows-1251", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("Reader: %v", err)
	}
	if got := readAll(t, r); got != "Привет" {
		t.Errorf("получено %q, ожидалось %q", got, "Привет")
	}
}

// Потоковый транслятор не должен терять данные при мелких буферах Read.
func TestUTF16ReaderSmallReads(t *testing.T) {
	text := strings.Repeat("А", 5000)
	raw := encodeUTF16(text, false)
	r, err := Reader("utf-16", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("Reader: %v", err)
	}
	var out bytes.Buffer
	buf := make([]byte, 3) // заведомо меньше одного символа UTF-8
	for {
		n, rerr := r.Read(buf)
		out.Write(buf[:n])
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			t.Fatalf("Read: %v", rerr)
		}
	}
	if out.String() != text {
		t.Fatalf("данные потерялись: len=%d, ожидалось %d", out.Len(), len(text))
	}
}

// Главный для библиотеки случай: FB2 в UTF-16, объявивший себя "utf-16".
// encoding/xml в таком случае применил бы СВОЙ декодер UTF-16 поверх
// нашего UTF-8 (двойное декодирование) — поэтому объявление снимается.
// Тест проверяет разбор настоящим xml.Decoder, а не только чтение байтов.
func TestDecodeReaderXMLUTF16Decl(t *testing.T) {
	for _, be := range []bool{false, true} {
		for _, decl := range []string{"utf-16", "UTF-8"} {
			src := `<?xml version="1.0" encoding="` + decl + `"?><FictionBook><book-title>Тест</book-title></FictionBook>`
			dec := xml.NewDecoder(DecodeReader(bytes.NewReader(encodeUTF16(src, be))))
			dec.Strict = false
			dec.CharsetReader = Reader
			var root string
			for {
				tok, err := dec.Token()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatalf("be=%v decl=%q: %v", be, decl, err)
				}
				if se, ok := tok.(xml.StartElement); ok {
					root = se.Name.Local
					break
				}
			}
			if root != "FictionBook" {
				t.Errorf("be=%v decl=%q: корень %q, ожидался FictionBook", be, decl, root)
			}
		}
	}
}

// UTF-8 без BOM и без объявления должен идти без лишних буферов
// (важно для скорости скана на 700 тыс. книг: лишний bufio на каждой книге).
func TestDecodeReaderPlainPassthrough(t *testing.T) {
	src := bytes.NewReader([]byte(`<FictionBook/>`))
	got := readAll(t, DecodeReader(src))
	if got != `<FictionBook/>` {
		t.Errorf("получено %q", got)
	}
}

func TestDecodeReaderXMLVersion101(t *testing.T) {
	const cp1251Text = "\xcf\xf0\xe8\xe2\xe5\xf2"
	tests := []struct {
		name string
		raw  []byte
	}{
		{"UTF-8", []byte(`<?xml version="1.01" encoding="UTF-8"?><FictionBook>Привет</FictionBook>`)},
		{"Windows-1251", []byte(`<?xml version='1.01' encoding="windows-1251" standalone="yes"?><FictionBook>` + cp1251Text + `</FictionBook>`)},
		{"UTF-16", encodeUTF16(`<?xml version="1.01" encoding="utf-16"?><FictionBook>Привет</FictionBook>`, true)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dec := xml.NewDecoder(DecodeReader(bytes.NewReader(tt.raw)))
			dec.CharsetReader = Reader
			var book struct {
				Text string `xml:",chardata"`
			}
			if err := dec.Decode(&book); err != nil {
				t.Fatal(err)
			}
			if book.Text != "Привет" {
				t.Fatalf("текст = %q, ожидался Привет", book.Text)
			}
		})
	}
}

func TestDecodeReaderPreservesOtherVersionValues(t *testing.T) {
	for _, src := range []string{
		`<?xml version="1.1"?><FictionBook version="1.01"/>`,
		`<?xml-stylesheet version="1.01"?><FictionBook/>`,
		`<FictionBook version="1.01"/>`,
	} {
		if got := readAll(t, DecodeReader(strings.NewReader(src))); got != src {
			t.Errorf("документ изменился: %q, ожидался %q", got, src)
		}
	}
}

// KOI8-R декодируется через CharsetReader XML и потоковый Reader.
func TestReaderKOI8R(t *testing.T) {
	raw := []byte{0xF0, 0xD2, 0xC9, 0xD7, 0xC5, 0xD4} // "Привет" в KOI8-R
	for _, label := range []string{"koi8-r", "KOI8-R", "koi8r"} {
		r, err := Reader(label, bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("Reader(%q): %v", label, err)
		}
		if got := readAll(t, r); got != "Привет" {
			t.Errorf("Reader(%q) = %q, ожидалось Привет", label, got)
		}
	}
	src := append([]byte(`<?xml version="1.0" encoding="koi8-r"?><FictionBook><book-title>`), raw...)
	src = append(src, []byte(`</book-title></FictionBook>`)...)
	dec := xml.NewDecoder(DecodeReader(bytes.NewReader(src)))
	dec.Strict = false
	dec.CharsetReader = Reader
	var book struct {
		Title string `xml:"book-title"`
	}
	if err := dec.Decode(&book); err != nil {
		t.Fatalf("decode koi8-r: %v", err)
	}
	if book.Title != "Привет" {
		t.Errorf("title = %q, ожидалось Привет", book.Title)
	}
}

// Длинное XML-объявление UTF-16 (больше старых 300 символов) не должно
// оставлять encoding="utf-16" и приводить к двойному декодированию.
func TestDecodeReaderLongUTF16Declaration(t *testing.T) {
	decl := `<?xml version="1.0" encoding="utf-16" standalone="yes"` + strings.Repeat(" ", 1500) + `?>`
	src := decl + `<FictionBook><book-title>Тест</book-title></FictionBook>`
	for _, be := range []bool{false, true} {
		for _, withBOM := range []bool{true, false} {
			raw := encodeUTF16(src, be)
			if !withBOM {
				raw = raw[2:]
			}
			dec := xml.NewDecoder(DecodeReader(bytes.NewReader(raw)))
			dec.Strict = false
			dec.CharsetReader = Reader
			var book struct {
				Title string `xml:"book-title"`
			}
			if err := dec.Decode(&book); err != nil {
				t.Fatalf("be=%v bom=%v: %v", be, withBOM, err)
			}
			if book.Title != "Тест" {
				t.Errorf("be=%v bom=%v: title=%q", be, withBOM, book.Title)
			}
		}
	}
}

// Длинный XML-комментарий после объявления в UTF-16 не ломает определение.
func TestDecodeReaderLongUTF16Comment(t *testing.T) {
	src := `<?xml version="1.0" encoding="utf-16"?><!--` +
		strings.Repeat("комментарий ", 500) +
		`--><FictionBook><book-title>Тест</book-title></FictionBook>`
	for _, be := range []bool{false, true} {
		raw := encodeUTF16(src, be)
		dec := xml.NewDecoder(DecodeReader(bytes.NewReader(raw)))
		dec.Strict = false
		dec.CharsetReader = Reader
		var book struct {
			Title string `xml:"book-title"`
		}
		if err := dec.Decode(&book); err != nil {
			t.Fatalf("be=%v: %v", be, err)
		}
		if book.Title != "Тест" {
			t.Errorf("be=%v: title=%q", be, book.Title)
		}
	}
}
