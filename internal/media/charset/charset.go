// Package charset декодирует кириллические кодировки FB2 в UTF-8 через xml.Decoder.CharsetReader.
package charset

import (
	"bufio"
	"bytes"
	"encoding/xml"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"
)

// cp1251High — отображение байтов 0x80..0xFF в кодовые точки Unicode.
// 0x00..0x7F совпадают с ASCII. Таблица соответствует Windows-1251.
var cp1251High = [128]rune{
	0x0402, 0x0403, 0x201A, 0x0453, 0x201E, 0x2026, 0x2020, 0x2021,
	0x20AC, 0x2030, 0x0409, 0x2039, 0x040A, 0x040C, 0x040B, 0x040F,
	0x0452, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014,
	0xFFFD, 0x2122, 0x0459, 0x203A, 0x045A, 0x045C, 0x045B, 0x045F,
	0x00A0, 0x040E, 0x045E, 0x0408, 0x00A4, 0x0490, 0x00A6, 0x00A7,
	0x0401, 0x00A9, 0x0404, 0x00AB, 0x00AC, 0x00AD, 0x00AE, 0x0407,
	0x00B0, 0x00B1, 0x0406, 0x0456, 0x0491, 0x00B5, 0x00B6, 0x00B7,
	0x0451, 0x2116, 0x0454, 0x00BB, 0x0458, 0x0405, 0x0455, 0x0457,
	0x0410, 0x0411, 0x0412, 0x0413, 0x0414, 0x0415, 0x0416, 0x0417,
	0x0418, 0x0419, 0x041A, 0x041B, 0x041C, 0x041D, 0x041E, 0x041F,
	0x0420, 0x0421, 0x0422, 0x0423, 0x0424, 0x0425, 0x0426, 0x0427,
	0x0428, 0x0429, 0x042A, 0x042B, 0x042C, 0x042D, 0x042E, 0x042F,
	0x0430, 0x0431, 0x0432, 0x0433, 0x0434, 0x0435, 0x0436, 0x0437,
	0x0438, 0x0439, 0x043A, 0x043B, 0x043C, 0x043D, 0x043E, 0x043F,
	0x0440, 0x0441, 0x0442, 0x0443, 0x0444, 0x0445, 0x0446, 0x0447,
	0x0448, 0x0449, 0x044A, 0x044B, 0x044C, 0x044D, 0x044E, 0x044F,
}

// koi8rHigh — отображение байтов 0x80..0xFF в кодовые точки Unicode
// для кодировки KOI8-R (0x00..0x7F совпадают с ASCII).
var koi8rHigh = [128]rune{
	0x2500, 0x2502, 0x250C, 0x2510, 0x2514, 0x2518, 0x251C, 0x2524,
	0x252C, 0x2534, 0x253C, 0x2580, 0x2584, 0x2588, 0x258C, 0x2590,
	0x2591, 0x2592, 0x2593, 0x2320, 0x25A0, 0x2219, 0x221A, 0x2248,
	0x2264, 0x2265, 0x00A0, 0x2321, 0x00B0, 0x00B2, 0x00B7, 0x00F7,
	0x2550, 0x2551, 0x2552, 0x0451, 0x2553, 0x2554, 0x2555, 0x2556,
	0x2557, 0x2558, 0x2559, 0x255A, 0x255B, 0x255C, 0x255D, 0x255E,
	0x255F, 0x2560, 0x2561, 0x0401, 0x2562, 0x2563, 0x2564, 0x2565,
	0x2566, 0x2567, 0x2568, 0x2569, 0x256A, 0x256B, 0x256C, 0x00A9,
	0x044E, 0x0430, 0x0431, 0x0446, 0x0434, 0x0435, 0x0444, 0x0433,
	0x0445, 0x0438, 0x0439, 0x043A, 0x043B, 0x043C, 0x043D, 0x043E,
	0x043F, 0x044F, 0x0440, 0x0441, 0x0442, 0x0443, 0x0436, 0x0432,
	0x044C, 0x044B, 0x0437, 0x0448, 0x044D, 0x0449, 0x0447, 0x044A,
	0x042E, 0x0410, 0x0411, 0x0426, 0x0414, 0x0415, 0x0424, 0x0413,
	0x0425, 0x0418, 0x0419, 0x041A, 0x041B, 0x041C, 0x041D, 0x041E,
	0x041F, 0x042F, 0x0420, 0x0421, 0x0422, 0x0423, 0x0416, 0x0412,
	0x042C, 0x042B, 0x0417, 0x0428, 0x042D, 0x0429, 0x0427, 0x042A,
}

// Reader преобразует поток в UTF-8. BOM имеет приоритет над XML-декларацией:
// встречаются файлы UTF-16 с объявленной UTF-8. Неизвестная кодировка оставляет поток как есть.
func Reader(label string, input io.Reader) (io.Reader, error) {
	enc := normalizeLabel(label)
	// BOM читаем из небольшой головы потока и возвращаем её обратно
	// (или отрезаем, если это BOM UTF-8).
	r, bom := readBOM(input)
	if bom == BOMUTF16LE || bom == BOMUTF16BE {
		return buffered(newUTF16Reader(r, bom)), nil
	}
	if br, ok := r.(*bufio.Reader); ok {
		switch enc {
		case "utf-16", "utf16", "utf-16le", "utf-16be", "ucs-2", "unicode":
			// Объявление снимаем: иначе декодер применит свой UTF-16 поверх нашего.
			return buffered(newUTF16ReaderNoBOM(stripUTF16DeclByName(br, enc), enc)), nil
		}
	}
	switch enc {
	case "windows-1251", "cp1251", "win1251", "win-1251", "x-cp1251":
		return buffered(&charmapReader{src: r, table: &cp1251High}), nil
	case "koi8-r", "koi8r", "koi8":
		return buffered(&charmapReader{src: r, table: &koi8rHigh}), nil
	case "utf-8", "utf8", "us-ascii", "ascii", "":
		return r, nil
	default:
		// Неизвестная кодировка — читаем как есть (best effort).
		return r, nil
	}
}

// DecodeReader — то же, что Reader, но для потока, который передаётся
// в encoding/xml как есть (dec.CharsetReader не вызывается, если файл
// объявлен как UTF-8 и BOM не изменил этого решения).
//
// Причина существования: encoding/xml смотрит ТОЛЬКО на объявление
// кодировки и не проверяет BOM. Файл в UTF-16 с BOM, объявивший себя
// "UTF-8" (реальные книги из Flibusta), падает с ошибкой
// "invalid UTF-8". Поэтому поток проверяет BOM ещё до разбора XML.
//
// Для распространённых "хороших" случаев (нет BOM и ISO-8859-1/UTF-8)
// возвращается исходный reader: декодер XML умеет работать с ними сам,
// и лишний буфер не нужен — на скане 700 тыс. книг это существенно.
func DecodeReader(input io.Reader) io.Reader {
	br := bufio.NewReaderSize(input, 4096)
	head, _ := br.Peek(3)
	switch {
	case len(head) >= 2 && head[0] == 0xFF && head[1] == 0xFE:
		_, _ = br.Discard(2)
		br = buffered(newUTF16ReaderFromBuffered(stripUTF16Decl(br, false), false))
	case len(head) >= 2 && head[0] == 0xFE && head[1] == 0xFF:
		_, _ = br.Discard(2)
		br = buffered(newUTF16ReaderFromBuffered(stripUTF16Decl(br, true), true))
	case len(head) >= 3 && head[0] == 0xEF && head[1] == 0xBB && head[2] == 0xBF:
		_, _ = br.Discard(3)
	case len(head) >= 2 && head[0] != 0 && head[1] == 0:
		// Похоже на UTF-16LE без BOM: "<\u0000?\u0000x\u0000" — ASCII через нули.
		br = buffered(newUTF16ReaderFromBuffered(stripUTF16Decl(br, false), false))
	case len(head) >= 2 && head[0] == 0 && head[1] != 0:
		// UTF-16BE без BOM: "\u0000<\u0000?"
		br = buffered(newUTF16ReaderFromBuffered(stripUTF16Decl(br, true), true))
	}
	return normalizeXMLVersion(br)
}

// NewXMLDecoder создаёт терпимый XML-декодер с поддержкой кодировок FB2.
func NewXMLDecoder(input io.Reader) *xml.Decoder {
	dec := xml.NewDecoder(DecodeReader(input))
	dec.Strict = false
	dec.CharsetReader = Reader
	return dec
}

var xmlVersion101 = regexp.MustCompile(`^<\?xml[ \t\r\n]+version[ \t\r\n]*=[ \t\r\n]*("1\.01"|'1\.01')`)

// normalizeXMLVersion исправляет опечатку 1.01 в объявлениях старых FB2.
// Меняем только значение версии, сохраняя исходную кодировку документа.
func normalizeXMLVersion(src *bufio.Reader) *bufio.Reader {
	prefix, _ := src.Peek(len("<?xml"))
	if !bytes.Equal(prefix, []byte("<?xml")) {
		return src
	}
	head, _ := src.Peek(128)
	if !bytes.Contains(head, []byte("1.01")) {
		return src
	}
	match := xmlVersion101.FindSubmatchIndex(head)
	if match == nil {
		return src
	}

	versionEnd := match[3] - 1 // закрывающая кавычка
	fixed := bytes.Clone(head[:versionEnd-1])
	_, _ = src.Discard(versionEnd)
	return buffered(io.MultiReader(bytes.NewReader(fixed), src))
}

// buffered оборачивает транслятор в bufio.Reader.
//
// Это не оптимизация, а требование encoding/xml: при разборе объявления
// кодировки декодер читает байты по одному (ReadByte) и возвращает
// последний обратно (UnreadByte). Поток без io.ByteScanner он читает
// заново с середины — корневой элемент теряется, и FB2 приходит как
// «мусорный текст» вместо <FictionBook>.
func buffered(r io.Reader) *bufio.Reader {
	return bufio.NewReaderSize(r, 4096)
}

// charmapReader — потоковый транскодер однобайтовой кодировки (cp1251,
// koi8-r) в UTF-8. Читает «сырые» байты из src и отдаёт уже UTF-8.
// Работает инкрементально (буфер на запрос), поэтому не требует
// загрузки всего файла в память — важно для больших FB2.
type charmapReader struct {
	src   io.Reader
	table *[128]rune
	buf   []byte // остаток неотданных UTF-8 байт
	err   error
}

func (r *charmapReader) Read(p []byte) (int, error) {
	// Сначала отдаём то, что осталось с прошлого раза.
	if len(r.buf) > 0 {
		n := copy(p, r.buf)
		r.buf = r.buf[n:]
		return n, nil
	}
	if r.err != nil {
		return 0, r.err
	}

	// Читаем порцию исходных (однобайтовых) данных и транслируем.
	// На 1 исходный байт — максимум 2 байта UTF-8 для cp1251.
	const chunk = 4096
	raw := make([]byte, chunk)
	n, err := r.src.Read(raw)
	if n > 0 {
		out := toUTF8(raw[:n], r.table)
		if len(out) > 0 {
			// Помещаем в буфер; отдаём в p столько, сколько влезет.
			r.buf = out
			c := copy(p, r.buf)
			r.buf = r.buf[c:]
			if err == io.EOF {
				// Отложим EOF до следующего вызова, когда буфер опустеет.
				if len(r.buf) > 0 {
					return c, nil
				}
				r.err = io.EOF
				return c, nil
			}
			return c, nil
		}
	}
	if err != nil {
		r.err = err
		return 0, err
	}
	return 0, nil
}

func normalizeLabel(label string) string {
	return strings.ToLower(strings.TrimSpace(label))
}

// toUTF8 транслирует однобайтовую кодировку в UTF-8 по таблице.
// Байты 0x00..0x7F копируются как есть; 0x80..0xFF — через таблицу.
func toUTF8(in []byte, table *[128]rune) []byte {
	out := make([]byte, 0, len(in)*2)
	var buf [utf8.UTFMax]byte
	for _, b := range in {
		if b < 0x80 {
			out = append(out, b)
			continue
		}
		r := table[b-0x80]
		n := utf8.EncodeRune(buf[:], r)
		out = append(out, buf[:n]...)
	}
	return out
}
