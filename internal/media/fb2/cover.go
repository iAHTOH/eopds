package fb2

import (
	"encoding/base64"
	"encoding/xml"
	"errors"
	"io"
	"strings"

	"github.com/iAHTOH/eopds/internal/media/charset"
	"github.com/iAHTOH/eopds/internal/media/metadata"
)

// ErrNoCover — в файле нет обложки (нет <coverpage> или <binary>).
var ErrNoCover = errors.New("fb2: no cover")

// Cover — извлечённая обложка.
type Cover struct {
	Data        []byte
	ContentType string
}

// Ext возвращает расширение файла по Content-Type (без точки).
func (c Cover) Ext() string {
	switch strings.ToLower(c.ContentType) {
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
	}

	foundRoot := data != nil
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
	}
	return scan, data, nil
}

func (s *coverScan) readToken(token xml.Token) {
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
			s.base64.Write(t)
		}
	case xml.EndElement:
		switch strings.ToLower(t.Name.Local) {
		case "coverpage":
			s.inCoverpage = false
		case "binary":
			s.inCoverBinary = false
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
		s.beforeReference[id] = struct{}{}
	}
}

func (s *coverScan) decode() (Cover, error) {
	if s.base64.Len() == 0 {
		return Cover{}, ErrNoCover
	}
	raw := strings.Join(strings.Fields(s.base64.String()), "")
	data, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return Cover{}, err
	}
	contentType := s.contentType
	if contentType == "" {
		contentType = "image/jpeg"
	}
	return Cover{Data: data, ContentType: contentType}, nil
}
