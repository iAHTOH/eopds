package charset

import (
	"bufio"
	"bytes"
	"io"
	"unicode/utf16"
	"unicode/utf8"
)

type bomKind int

const (
	BOMNone    bomKind = iota // BOM нет
	BOMUTF16LE                // FF FE
	BOMUTF16BE                // FE FF
)

// readBOM заглядывает в начало потока и определяет метку порядка байтов.
//
// Возвращает reader, который отдаёт поток с начала; для UTF-8 BOM
// отрезан (декодеру XML он не нужен и попадает в текст как лишний символ).
func readBOM(input io.Reader) (io.Reader, bomKind) {
	br := bufio.NewReaderSize(input, 4096)
	head, _ := br.Peek(3)
	switch {
	case len(head) >= 2 && head[0] == 0xFF && head[1] == 0xFE:
		return br, BOMUTF16LE
	case len(head) >= 2 && head[0] == 0xFE && head[1] == 0xFF:
		return br, BOMUTF16BE
	case len(head) >= 3 && head[0] == 0xEF && head[1] == 0xBB && head[2] == 0xBF:
		// UTF-8 с BOM: сам BOM декодеру XML не нужен, срезаем и
		// сообщаем, что поток остаётся UTF-8 (отдельный BOMUTF8 —
		// только маркер, к UTF-16 он отношения не имеет).
		_, _ = br.Discard(3)
		return br, BOMNone
	}
	return br, BOMNone
}

// stripUTF16DeclByName — вариант для потока без BOM: порядок байтов
// берётся из объявления (utf-16le/utf-16be) либо угадывается по нулевым байтам.
func stripUTF16DeclByName(src *bufio.Reader, label string) *bufio.Reader {
	bigEndian := false
	switch label {
	case "utf-16be":
		bigEndian = true
	case "utf-16le":
		bigEndian = false
	default:
		head, _ := src.Peek(2)
		bigEndian = len(head) == 2 && head[0] == 0x00 && head[1] != 0x00
	}
	return stripUTF16Decl(src, bigEndian)
}

func stripBytes(decl []byte) string {
	var fixed bytes.Buffer
	fixed.WriteString("<?xml")
	rest := decl[len("<?xml"):]
	for {
		i := bytes.Index(rest, []byte("encoding"))
		if i < 0 {
			fixed.Write(rest)
			break
		}
		fixed.Write(rest[:i])
		rest = rest[i+len("encoding"):]
		if k := bytes.IndexByte(rest, '='); k >= 0 {
			rest = rest[k+1:]
		}
		k := 0
		for k < len(rest) && (rest[k] == ' ' || rest[k] == '\t') {
			k++
		}
		if k < len(rest) && (rest[k] == '"' || rest[k] == '\'') {
			q := rest[k]
			k++
			for k < len(rest) && rest[k] != q {
				k++
			}
			if k < len(rest) {
				k++
			}
		}
		rest = rest[k:]
	}
	return fixed.String()
}

// maxUTF16Preamble — сколько сырых байт UTF-16 готовы прочитать в поисках
// XML-объявления. Старый предел в 300 декодированных символов обрывал
// длинные объявления (с standalone/атрибутами/пробелами) и оставлял
// encoding="utf-16", из-за чего encoding/xml декодировал поток дважды.
const maxUTF16Preamble = 64 << 10

// decodeUTF16Probe переводит префикс UTF-16 в UTF-8 для поиска объявления.
func decodeUTF16Probe(probe []byte, bigEndian bool) []byte {
	tr := newUTF16ReaderFromBuffered(bytes.NewReader(probe), bigEndian)
	decoded, _ := io.ReadAll(tr)
	return decoded
}

// readUTF16Preamble читает из src минимальный префикс, достаточный для
// определения XML-объявления: пока префикс может оказаться началом "<?xml",
// но закрывающего "?>" ещё нет, читаем дальше (до maxUTF16Preamble).
// Прочитанные байты возвращаются вызывающему, чтобы не потерять их.
func readUTF16Preamble(src *bufio.Reader, bigEndian bool) []byte {
	var probe []byte
	buf := make([]byte, 512)
	for len(probe) < maxUTF16Preamble {
		n, err := src.Read(buf)
		if n > 0 {
			probe = append(probe, buf[:n]...)
			aligned := len(probe) - len(probe)%2
			decoded := decodeUTF16Probe(probe[:aligned], bigEndian)
			if len(decoded) == 0 {
				if err != nil {
					return probe
				}
				continue
			}
			if !bytes.HasPrefix(decoded, []byte("<?xml")) {
				// Префикс уже не может стать "<?xml" — объявления нет.
				if len(decoded) >= len("<?xml") || !bytes.HasPrefix([]byte("<?xml"), decoded) {
					return probe
				}
			} else if bytes.Contains(decoded, []byte("?>")) {
				return probe
			}
		}
		if err != nil {
			return probe
		}
	}
	return probe
}

// stripUTF16Decl убирает атрибут encoding из XML-объявления UTF-16-потока.
//
// Зачем: encoding/xml не доверяет потоку, который ему дали, а верит
// объявлению. Для encoding="utf-16" он запускает СВОЙ декодер UTF-16
// поверх уже раскодированного нами UTF-8 (двойное декодирование — из
// этого получался «мусор» вместо <FictionBook>). Убрав атрибут, мы
// оставляем декодеру единственный источник правды — наш поток.
//
// Работает по байтам СЫРОГО потока: голова переводится в UTF-8 тем же
// транслятором, а исправленное объявление возвращается в исходной
// кодировке. Преамбула читается потоково до "?>" (с разумным лимитом),
// поэтому длинные объявления и комментарии не ломают разбор.
func stripUTF16Decl(src *bufio.Reader, bigEndian bool) *bufio.Reader {
	probe := readUTF16Preamble(src, bigEndian)
	rebuild := func() *bufio.Reader {
		return bufio.NewReaderSize(io.MultiReader(bytes.NewReader(probe), src), 4096)
	}
	aligned := len(probe) - len(probe)%2
	if aligned < 2 {
		return rebuild()
	}
	decoded := decodeUTF16Probe(probe[:aligned], bigEndian)
	if !bytes.HasPrefix(decoded, []byte("<?xml")) {
		return rebuild()
	}
	end := bytes.Index(decoded, []byte("?>"))
	if end < 0 || !bytes.Contains(decoded[:end], []byte("encoding")) {
		return rebuild()
	}
	// Исправленное объявление — обратно в UTF-16, тем же порядком байтов.
	fixedUTF8 := stripBytes(decoded[:end]) + "?>"
	units := utf16.Encode([]rune(fixedUTF8))
	fixed := make([]byte, 0, len(units)*2)
	for _, u := range units {
		if bigEndian {
			fixed = append(fixed, byte(u>>8), byte(u))
		} else {
			fixed = append(fixed, byte(u), byte(u>>8))
		}
	}
	// Сколько байт исходного потока занимает старое объявление.
	oldUnits := utf16.Encode([]rune(string(decoded[:end+2])))
	consumed := len(oldUnits) * 2
	if consumed > len(probe) {
		consumed = len(probe)
	}
	return bufio.NewReaderSize(io.MultiReader(
		bytes.NewReader(fixed),
		bytes.NewReader(probe[consumed:]),
		src,
	), 4096)
}

// UTF16Reader — потоковый транскодер UTF-16 -> UTF-8.
//
// Читает по одному кодовому элементу (2 байта), собирает суррогатные пары
// и отдаёт UTF-8. Память не растёт с размером файла; данные не теряются
// при маленьких буферах Read (недописанный символ остаётся внутри до
// следующего вызова).
type UTF16Reader struct {
	src io.Reader
	// bigEndian — порядок байтов в потоке.
	bigEndian bool
	// pending — уже переведённые в UTF-8 байты, ждущие отдачи.
	pending []byte
	// raw — сырые байты, прочитанные, но ещё не переведённые.
	raw []byte
	// srcErr — ошибка источника, которую надо вернуть после исчерпания данных.
	srcErr error
}

// newUTF16Reader создаёт транскодер для потока с найденным BOM.
// Сам BOM уже прочитан (Peek), здесь его пропускаем.
func newUTF16Reader(src io.Reader, bom bomKind) *UTF16Reader {
	if br, ok := src.(*bufio.Reader); ok {
		_, _ = br.Discard(2)
	}
	return &UTF16Reader{src: src, bigEndian: bom == BOMUTF16BE}
}

// newUTF16ReaderFromBuffered создаёт транскодер для потока, у которого
// BOM уже срезан вызывающей стороной.
func newUTF16ReaderFromBuffered(src io.Reader, bigEndian bool) *UTF16Reader {
	return &UTF16Reader{src: src, bigEndian: bigEndian}
}

// newUTF16ReaderNoBOM создаёт транскодер для потока без BOM.
//
// В объявлении utf-16le/utf-16be порядок байтов задан явно. Для общего
// «utf-16» угадываем по первым двум байтам: в начале XML первым идёт '<'
// (0x3C), поэтому UTF-16LE начинается с "3C 00", UTF-16BE — с "00 3C".
func newUTF16ReaderNoBOM(src io.Reader, label string) *UTF16Reader {
	switch label {
	case "utf-16le":
		return &UTF16Reader{src: src, bigEndian: false}
	case "utf-16be":
		return &UTF16Reader{src: src, bigEndian: true}
	}
	br := bufio.NewReaderSize(src, 4096)
	head, _ := br.Peek(2)
	bigEndian := len(head) == 2 && head[0] == 0x00 && head[1] != 0x00
	return &UTF16Reader{src: br, bigEndian: bigEndian}
}

func (r *UTF16Reader) Read(p []byte) (int, error) {
	for {
		if len(r.pending) > 0 {
			n := copy(p, r.pending)
			r.pending = r.pending[n:]
			return n, nil
		}
		if r.srcErr != nil {
			err := r.srcErr
			r.srcErr = nil
			return 0, err
		}

		tmp := make([]byte, 4096)
		n, err := r.src.Read(tmp)
		if n > 0 {
			r.raw = append(r.raw, tmp[:n]...)
		}
		if err != nil {
			r.srcErr = err
		}
		r.pending = r.translate()

		if len(r.pending) > 0 {
			continue // отдадим в начале следующей итерации
		}
		if r.srcErr != nil {
			// Нечётный хвост (1 байт) при EOF отбрасываем: поток закончился.
			r.raw = nil
			err := r.srcErr
			r.srcErr = nil
			return 0, err
		}
		if n == 0 {
			// Источник ничего не дал и не сообщил об ошибке: не зацикливаемся.
			return 0, nil
		}
	}
}

// translate переводит накопленные сырые байты в UTF-8 и возвращает
// готовые байты. Неполный кодовый элемент (1 байт) и незавершённая
// суррогатная пара остаются в r.raw до следующего чтения.
func (r *UTF16Reader) translate() []byte {
	if len(r.raw) < 2 {
		return nil
	}
	out := make([]byte, 0, len(r.raw))
	var buf [utf8.UTFMax]byte
	i := 0
	for i+1 < len(r.raw) {
		u := r.unit(r.raw[i], r.raw[i+1])
		consumed := 2
		if utf16.IsSurrogate(u) {
			// Суррогатная пара занимает 4 байта. Если второго элемента
			// пока нет, оставляем пару до следующего чтения.
			if i+3 >= len(r.raw) {
				break
			}
			next := r.unit(r.raw[i+2], r.raw[i+3])
			if dec := utf16.DecodeRune(u, next); dec != utf8.RuneError {
				u = dec
				consumed = 4
			} else {
				u = utf8.RuneError // битая пара: заменяем, поток не рвём
			}
		}
		n := utf8.EncodeRune(buf[:], u)
		out = append(out, buf[:n]...)
		i += consumed
	}
	r.raw = r.raw[i:]
	return out
}

// unit собирает кодовый элемент из двух байтов с учётом порядка байтов.
func (r *UTF16Reader) unit(b0, b1 byte) rune {
	if r.bigEndian {
		return rune(b0)<<8 | rune(b1)
	}
	return rune(b1)<<8 | rune(b0)
}
