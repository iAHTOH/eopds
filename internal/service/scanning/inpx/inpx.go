// Package inpx читает ZIP-индекс. Каждая строка .inp описывает одну книгу в UTF-8.
// Поля разделяются байтом 0x04, значения списков двоеточием. Допускается BOM.
// structure.info задаёт порядок полей. Без него применяется defaultStructure для Flibusta.
package inpx

import (
	"archive/zip"
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"

	meta "github.com/iAHTOH/eopds/internal/media/metadata"
)

// Ограничения на распаковку INPX защищают контейнер от zip-bomb/OOM.
const (
	maxStructureInfoSize = 1 << 20   // 1 МиБ на structure.info
	maxInpLineSize       = 1 << 20   // 1 МиБ на одну строку .inp
	maxInpFileSize       = 512 << 20 // 512 МиБ на весь .inp-файл
)

var (
	ErrStructureTooLarge = errors.New("inpx: structure.info too large")
	ErrEntryTooLarge     = errors.New("inpx: index entry too large")
	ErrLineTooLong       = errors.New("inpx: line too long")
)

// Поле — код поля в структуре индекса.
type Field = string

// Известные коды полей (structure.info). Регистр кодов не важен.
const (
	FieldAuthor   Field = "AUTHOR"
	FieldGenre    Field = "GENRE"
	FieldTitle    Field = "TITLE"
	FieldSeries   Field = "SERIES"
	FieldSerno    Field = "SERNO"
	FieldFile     Field = "FILE"
	FieldSize     Field = "SIZE"
	FieldLibID    Field = "LIBID"
	FieldDel      Field = "DEL"
	FieldExt      Field = "EXT"
	FieldDate     Field = "DATE"
	FieldLang     Field = "LANG"
	FieldLibRate  Field = "LIBRATE"
	FieldKeywords Field = "KEYWORDS"
)

var defaultStructure = []Field{
	FieldAuthor, FieldGenre, FieldTitle, FieldSeries, FieldSerno, FieldFile,
	FieldSize, FieldLibID, FieldDel, FieldExt, FieldDate, FieldLang,
	FieldLibRate, FieldKeywords,
}

// Разделители формата.
const (
	fieldSep   = 0x04 // между полями строки индекса
	valueSep   = ':'  // между значениями одного поля (авторы, жанры)
	valueEmpty = 0x00 // пустое значение
)

type Entry struct {
	Missing  meta.MissingFields
	Authors  []string // полные имена авторов
	Genres   []string // коды жанров
	Title    string
	Series   string
	SeqNo    int    // номер книги в серии (0 — не задан)
	File     string // имя файла в архиве без расширения
	Size     int64  // размер файла в байтах
	LibID    string // идентификатор книги в библиотеке
	Deleted  bool   // DEL=1 — книга помечена к удалению
	Ext      string // расширение без точки: fb2, pdf, ...
	Date     string // дата добавления (ГГГГ-ММ-ДД)
	Lang     string // код языка: ru, en, ...
	LibRate  int    // рейтинг библиотеки 0..5 (0 = нет оценки)
	Keywords string // ключевые слова

	// Archive — базовое имя .inp без расширения. В Flibusta оно задаёт имя ZIP.
	Archive string
}

type Structure struct {
	fields []Field
}

// NewStructure создаёт структуру из списка кодов (например, из structure.info).
// Пустые коды и неизвестные поля сохраняются как есть (позиции важны).
func NewStructure(codes []string) *Structure {
	s := &Structure{fields: make([]Field, 0, len(codes))}
	for _, c := range codes {
		s.fields = append(s.fields, strings.ToUpper(strings.TrimSpace(c)))
	}
	if len(s.fields) == 0 {
		s.fields = append(s.fields, defaultStructure...)
	}
	return s
}

func DefaultStructure() *Structure { return NewStructure(nil) }

// ParseStructure разбирает содержимое structure.info.
// Основной формат — по одному коду на строку; вариант с разделителем ";"
// в одну строку тоже поддерживается (иначе \r попал бы в код поля).
func ParseStructure(r io.Reader) (*Structure, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxStructureInfoSize+1))
	if err != nil {
		return nil, fmt.Errorf("inpx: read structure.info: %w", err)
	}
	if len(data) > maxStructureInfoSize {
		return nil, ErrStructureTooLarge
	}
	text := strings.TrimPrefix(string(data), "\ufeff")
	var codes []string
	for _, line := range strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if c := strings.TrimSpace(line); c != "" {
			codes = append(codes, c)
		}
	}
	if len(codes) == 1 && strings.Contains(codes[0], ";") {
		codes = codes[:0]
		for _, part := range strings.Split(text, ";") {
			if c := strings.TrimSpace(part); c != "" {
				codes = append(codes, c)
			}
		}
	}
	return NewStructure(codes), nil
}

// ParseEntry разбирает одну строку индекса в Entry по заданной структуре.
// Строка не должна содержать завершающих \r\n.
func ParseEntry(line []byte, st *Structure) (Entry, error) {
	e := Entry{Missing: meta.MissingAuthors | meta.MissingGenres | meta.MissingSeries |
		meta.MissingRestriction | meta.MissingLibraryRating}
	raw := splitBytes(line, fieldSep)
	if len(raw) == 0 {
		return e, errors.New("inpx: empty entry")
	}
	for i, code := range st.fields {
		if i >= len(raw) {
			break
		}
		val := string(raw[i])
		switch code {
		case FieldAuthor:
			e.Missing &^= meta.MissingAuthors
			e.Authors = splitValues(val)
		case FieldGenre:
			e.Missing &^= meta.MissingGenres
			e.Genres = splitValues(val)
		case FieldTitle:
			e.Title = strings.TrimSpace(val)
		case FieldSeries:
			e.Missing &^= meta.MissingSeries
			e.Series = strings.TrimSpace(val)
		case FieldSerno:
			e.SeqNo = parseSeqNo(val)
		case FieldFile:
			e.File = strings.TrimSpace(val)
		case FieldSize:
			e.Size = parseSize(val)
		case FieldLibID:
			e.LibID = strings.TrimSpace(val)
		case FieldDel:
			flag := strings.TrimSpace(val)
			if flag == "0" || flag == "1" || flag == "" {
				e.Missing &^= meta.MissingRestriction
			}
			e.Deleted = flag == "1"
		case FieldExt:
			e.Ext = strings.ToLower(strings.TrimSpace(val))
		case FieldDate:
			e.Date = strings.TrimSpace(val)
		case FieldLang:
			e.Lang = strings.TrimSpace(val)
		case FieldLibRate:
			e.Missing &^= meta.MissingLibraryRating
			e.LibRate = parseLibRate(val)
		case FieldKeywords:
			e.Keywords = strings.TrimSpace(val)
		}
	}
	return e, nil
}

// splitBytes разбивает b по байту sep, не создавая промежуточных строк.
func splitBytes(b []byte, sep byte) [][]byte {
	var out [][]byte
	start := 0
	for i := 0; i < len(b); i++ {
		if b[i] == sep {
			out = append(out, b[start:i])
			start = i + 1
		}
	}
	out = append(out, b[start:])
	return out
}

// splitValues разбивает значение поля на список по ':' и очищает 0x00.
func splitValues(s string) []string {
	s = strings.ReplaceAll(s, string(rune(valueEmpty)), "")
	var out []string
	for _, part := range strings.Split(s, string(rune(valueSep))) {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// parseSeqNo превращает строку в номер в серии (пусто/мусор → 0).
func parseSeqNo(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	// Иногда номер задан как "1.5" — берём целую часть.
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return int(f)
	}
	return 0
}

// parseSize превращает строку в размер файла в байтах (пусто/мусор → 0).
func parseSize(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		return n
	}
	return 0
}

// parseLibRate превращает строку в рейтинг 0..5 (вне диапазона → 0).
func parseLibRate(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		if f, ferr := strconv.ParseFloat(s, 64); ferr == nil {
			n = int(f)
		} else {
			return 0
		}
	}
	if n < 0 || n > 5 {
		return 0
	}
	return n
}

// Reader читает INPX-архив последовательно, отдавая записи индекса.
//
// Внутри архива индекс может лежать как .inp, так и .inp.gz; Reader читает
// только .inp-файлы (gzip-вариант будет добавлен при необходимости).
type Reader struct {
	zr     *zip.ReadCloser
	files  []*zip.File
	idx    int
	cur    io.ReadCloser
	br     *bufio.Reader
	st     *Structure
	closed bool

	// curName — базовое имя текущего .inp-файла (без расширения),
	// проставляется в Entry.Archive.
	curName string
}

// Open открывает INPX-архив и читает структуру (structure.info, если есть).
func Open(file string) (*Reader, error) {
	zr, err := zip.OpenReader(file)
	if err != nil {
		return nil, fmt.Errorf("inpx: open %s: %w", file, err)
	}
	r := &Reader{zr: zr, st: DefaultStructure()}
	for _, f := range zr.File {
		// Имя внутри архива может содержать каталоги — сравниваем базовое имя.
		base := strings.ToLower(path.Base(f.Name))
		if base == "structure.info" {
			if f.UncompressedSize64 > maxStructureInfoSize {
				_ = r.Close()
				return nil, fmt.Errorf("inpx: structure.info: %w", ErrStructureTooLarge)
			}
			rc, oerr := f.Open()
			if oerr != nil {
				_ = r.Close()
				return nil, fmt.Errorf("inpx: open structure.info: %w", oerr)
			}
			st, perr := ParseStructure(rc)
			_ = rc.Close()
			if perr != nil {
				_ = r.Close()
				return nil, fmt.Errorf("inpx: read structure.info: %w", perr)
			}
			r.st = st
			continue
		}
		if strings.HasSuffix(base, ".inp") {
			if f.UncompressedSize64 > maxInpFileSize {
				_ = r.Close()
				return nil, fmt.Errorf("inpx: %s: %w", f.Name, ErrEntryTooLarge)
			}
			r.files = append(r.files, f)
		}
	}
	return r, nil
}

// Next возвращает следующую запись индекса. io.EOF — конец архива.
func (r *Reader) Next() (Entry, error) {
	return r.NextContext(context.Background())
}

// NextContext — как Next, но прерывает чтение при отмене контекста.
func (r *Reader) NextContext(ctx context.Context) (Entry, error) {
	for {
		if err := ctx.Err(); err != nil {
			r.closeCur()
			return Entry{}, err
		}
		if r.br == nil {
			if r.idx >= len(r.files) {
				return Entry{}, io.EOF
			}
			f := r.files[r.idx]
			r.idx++
			if f.UncompressedSize64 > maxInpFileSize {
				return Entry{}, fmt.Errorf("inpx: %s: %w", f.Name, ErrEntryTooLarge)
			}
			rc, err := f.Open()
			if err != nil {
				return Entry{}, fmt.Errorf("inpx: open %s: %w", f.Name, err)
			}
			r.cur = rc
			// Имя .inp задаёт ZIP-архив с файлами книг (см. Entry.Archive).
			r.curName = strings.TrimSuffix(path.Base(f.Name), path.Ext(f.Name))
			limited := &maxBytesReader{r: rc, remaining: maxInpFileSize}
			r.br = bufio.NewReaderSize(limited, 256*1024)
		}
		line, err := readLineLimited(r.br, maxInpLineSize)
		if err != nil && !errors.Is(err, io.EOF) {
			r.closeCur()
			return Entry{}, fmt.Errorf("inpx: %s: %w", r.curName, err)
		}
		if len(line) > 0 {
			line = trimEOL(line)
			if len(line) == 0 {
				if err == io.EOF {
					r.closeCur()
					continue
				}
				continue
			}
			e, perr := ParseEntry(line, r.st)
			if perr != nil {
				r.closeCur()
				return Entry{}, fmt.Errorf("inpx: %s: %w", r.curName, perr)
			}
			e.Archive = r.curName
			return e, nil
		}
		if err != nil {
			r.closeCur()
			if errors.Is(err, io.EOF) {
				continue
			}
			return Entry{}, err
		}
	}
}

// maxBytesReader возвращает ошибку, если поток превышает заданный лимит.
type maxBytesReader struct {
	r         io.Reader
	remaining int64
	failed    bool
}

func (l *maxBytesReader) Read(p []byte) (int, error) {
	if l.failed {
		return 0, ErrEntryTooLarge
	}
	if l.remaining <= 0 {
		var probe [1]byte
		n, err := l.r.Read(probe[:])
		if n > 0 {
			l.failed = true
			return 0, ErrEntryTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > l.remaining {
		p = p[:l.remaining]
	}
	n, err := l.r.Read(p)
	l.remaining -= int64(n)
	return n, err
}

// readLineLimited читает строку до '\n', но не длиннее limit байт.
func readLineLimited(br *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		frag, err := br.ReadSlice('\n')
		if len(line)+len(frag) > limit {
			return nil, ErrLineTooLong
		}
		line = append(line, frag...)
		if err == nil {
			return line, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return line, err
	}
}

func (r *Reader) closeCur() {
	if r.cur != nil {
		_ = r.cur.Close()
		r.cur = nil
		r.br = nil
	}
}

// Rewind возвращает чтение к началу индекса, чтобы пройти его повторно.
//
// Нужен для двухпроходного чтения: первый проход собирает ключи живых
// книг, второй решает судьбу записей DEL=1 (копия это или изъятая книга).
func (r *Reader) Rewind() {
	if r.cur != nil {
		_ = r.cur.Close()
		r.cur = nil
	}
	r.br = nil
	r.idx = 0
	r.curName = ""
}

func (r *Reader) Close() error {
	if r.closed {
		return nil
	}
	r.closed = true
	r.closeCur()
	if r.zr != nil {
		return r.zr.Close()
	}
	return nil
}

// trimEOL убирает завершающие \r\n и начальный BOM.
func trimEOL(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		b = b[3:]
	}
	return b
}

// ReadFile разбирает одиночный .inp-файл, вызывая fn для каждой записи.
// Удобно для тестов и для случаев, когда индекс уже распакован.
func ReadFile(file string, fn func(Entry) error) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	st := DefaultStructure()
	limited := &maxBytesReader{r: f, remaining: maxInpFileSize}
	br := bufio.NewReaderSize(limited, 256*1024)
	for {
		line, rerr := readLineLimited(br, maxInpLineSize)
		if len(line) > 0 {
			if trimmed := trimEOL(line); len(trimmed) > 0 {
				e, perr := ParseEntry(trimmed, st)
				if perr != nil {
					return perr
				}
				e.Archive = strings.TrimSuffix(path.Base(file), path.Ext(file))
				if err := fn(e); err != nil {
					return err
				}
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return nil
			}
			return rerr
		}
	}
}
