package fb2

import (
	"encoding/base64"
	"encoding/xml"
	"errors"
	"io"
	"mime"
	"strings"

	"github.com/iAHTOH/eopds/internal/media/charset"
	"github.com/iAHTOH/eopds/internal/media/metadata"
)

// ErrNoCover — в файле нет обложки (нет <coverpage> или <binary>).
var ErrNoCover = errors.New("fb2: no cover")

var (
	// ErrCoverTooLarge возвращается, если base64 обложки превышает лимит.
	ErrCoverTooLarge = errors.New("fb2: cover exceeds size limit")
	// ErrTooManyBinaries возвращается при чрезмерном числе <binary> до ссылки на обложку.
	ErrTooManyBinaries = errors.New("fb2: too many binaries before cover reference")
)

const (
	maxCoverBase64   = 24 << 20 // максимальный объём base64-текста обложки
	maxCoverBytes    = 16 << 20 // максимальный размер декодированной обложки
	maxCoverBinaries = 1024     // максимум <binary> до ссылки на обложку
)

type Cover struct {
	Data        []byte
	ContentType string
}

// Ext возвращает расширение файла по Content-Type (без точки).
func (c Cover) Ext() string {
	mt := strings.ToLower(strings.TrimSpace(c.ContentType))
	if parsed, _, err := mime.ParseMediaType(mt); err == nil {
		mt = strings.ToLower(parsed)
	}
	switch mt {
	case "image/png":
		return "png"
	case "image/gif":
		return "gif"
	case "image/webp":
		return "webp"
	default:
		return "jpg"
	}
}

// normalizeCoverContentType нормализует Content-Type (отбрасывает параметры)
// и оставляет только известные типы изображений.
func normalizeCoverContentType(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "image/jpeg"
	}
	parsed, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return "image/jpeg"
	}
	parsed = strings.ToLower(parsed)
	switch parsed {
	case "image/jpeg", "image/png", "image/gif", "image/webp", "image/svg+xml":
		return parsed
	default:
		return "image/jpeg"
	}
}

// ExtractCover извлекает обложку и, по запросу, метаданные за один проход.
// Прочитанные метаданные возвращаются и при отсутствии или ошибке обложки.
// open повторно вызывается только если нужный binary стоял перед ссылкой.
func ExtractCover(open func() (io.ReadCloser, error), withMetadata bool) (Cover, *meta.BookData, error) {
	scan, data, err := scanCoverFile(open, withMetadata, "")
	if err != nil {
		return Cover{}, data, err
	}
	if _, earlier := scan.beforeReference[scan.id]; earlier && !scan.foundBinary {
		scan, _, err = scanCoverFile(open, false, scan.id)
		if err != nil {
			return Cover{}, data, err
		}
	}
	cover, err := scan.decode()
	return cover, data, err
}

type coverScan struct {
	id              string
	contentType     string
	base64          strings.Builder
	beforeReference map[string]struct{}
	inCoverpage     bool
	inCoverBinary   bool
	foundBinary     bool
	done            bool
	err             error
}

func scanCoverFile(open func() (io.ReadCloser, error), withMetadata bool, coverID string) (*coverScan, *meta.BookData, error) {
	reader, err := open()
	if err != nil {
		return nil, nil, err
	}
	defer reader.Close()

	dec := charset.NewXMLDecoder(reader)
	scan := &coverScan{id: coverID}
	var data *meta.BookData
	if withMetadata {
		parsed, err := parseMetadata(dec, scan.readToken)
		if err != nil {
			return nil, nil, err
		}
		data = &parsed
		if scan.err != nil {
			return nil, data, scan.err
		}
	}

	foundRoot := data != nil
	if !scan.done {
		for {
			token, err := dec.Token()
			if err != nil {
				if err != io.EOF && !foundRoot {
					return nil, data, err
				}
				break
			}
			if elem, ok := token.(xml.StartElement); ok && !foundRoot {
				if !strings.EqualFold(elem.Name.Local, "fictionbook") {
					return nil, data, ErrNotFB2
				}
				foundRoot = true
			}
			scan.readToken(token)
			if scan.err != nil {
				return nil, data, scan.err
			}
			if scan.done {
				break
			}
		}
	}
	return scan, data, nil
}

func (s *coverScan) readToken(token xml.Token) {
	if s.err != nil {
		return
	}
	switch t := token.(type) {
	case xml.StartElement:
		switch strings.ToLower(t.Name.Local) {
		case "coverpage":
			s.inCoverpage = true
		case "image":
			if s.inCoverpage && s.id == "" {
				for _, attr := range t.Attr {
					if strings.EqualFold(attr.Name.Local, "href") {
						s.id = strings.TrimPrefix(strings.TrimSpace(attr.Value), "#")
					}
				}
			}
		case "binary":
			s.startBinary(t.Attr)
		}
	case xml.CharData:
		if s.inCoverBinary {
			if s.base64.Len()+len(t) > maxCoverBase64 {
				s.err = ErrCoverTooLarge
				return
			}
			s.base64.Write(t)
		}
	case xml.EndElement:
		switch strings.ToLower(t.Name.Local) {
		case "coverpage":
			s.inCoverpage = false
		case "binary":
			if s.inCoverBinary {
				s.inCoverBinary = false
				s.done = true
			}
		}
	}
}

func (s *coverScan) startBinary(attrs []xml.Attr) {
	var id, contentType string
	for _, attr := range attrs {
		switch strings.ToLower(attr.Name.Local) {
		case "id":
			id = strings.TrimSpace(attr.Value)
		case "content-type":
			contentType = strings.TrimSpace(attr.Value)
		}
	}
	s.inCoverBinary = id != "" && id == s.id
	if s.inCoverBinary {
		s.foundBinary = true
		s.contentType = contentType
		s.base64.Reset()
	} else if s.id == "" && id != "" {
		// Для binary до ссылки достаточно запомнить идентификатор.
		if s.beforeReference == nil {
			s.beforeReference = make(map[string]struct{})
		}
		if _, exists := s.beforeReference[id]; !exists {
			if len(s.beforeReference) >= maxCoverBinaries {
				s.err = ErrTooManyBinaries
				return
			}
			s.beforeReference[id] = struct{}{}
		}
	}
}

func (s *coverScan) decode() (Cover, error) {
	if s.err != nil {
		return Cover{}, s.err
	}
	if s.base64.Len() == 0 {
		return Cover{}, ErrNoCover
	}
	data, err := decodeCoverBase64(s.base64.String(), maxCoverBytes)
	if err != nil {
		return Cover{}, err
	}
	contentType := normalizeCoverContentType(s.contentType)
	return Cover{Data: data, ContentType: contentType}, nil
}

// decodeCoverBase64 потоково удаляет пробельные символы и декодирует base64,
// не создавая промежуточных копий всей строки. Размер результата ограничен.
func decodeCoverBase64(raw string, limit int64) ([]byte, error) {
	dec := base64.NewDecoder(base64.StdEncoding, &base64SpaceReader{s: raw})
	data, err := io.ReadAll(io.LimitReader(dec, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrCoverTooLarge
	}
	return data, nil
}

// base64SpaceReader отдаёт байты строки без пробельных символов.
type base64SpaceReader struct {
	s string
	i int
}

func (r *base64SpaceReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	n := 0
	for n < len(p) && r.i < len(r.s) {
		b := r.s[r.i]
		r.i++
		switch b {
		case ' ', '\t', '\r', '\n', '\v', '\f':
			continue
		}
		p[n] = b
		n++
	}
	if n == 0 && r.i >= len(r.s) {
		return 0, io.EOF
	}
	return n, nil
}
