package bookformat

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/iAHTOH/eopds/internal/media/charset"
	"github.com/iAHTOH/eopds/internal/media/fb2"
	meta "github.com/iAHTOH/eopds/internal/media/metadata"
)

// Archive entries that need random access are streamed to a temporary file.
// Large entries remain available for download even if metadata is unavailable.
const MaxMetadataSource = 256 << 20
const maxXML = 2 << 20
const maxCover = 16 << 20

var ErrMetadataTooLarge = errors.New("book metadata source exceeds size limit")

var spoolSlots = make(chan struct{}, 2)

type contextReader struct {
	context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.Context.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func withFile(ctx context.Context, r io.Reader, size int64, read func(*os.File) error) error {
	if file, ok := r.(*os.File); ok {
		return read(file)
	}
	if size > MaxMetadataSource {
		return ErrMetadataTooLarge
	}
	select {
	case spoolSlots <- struct{}{}:
		defer func() { <-spoolSlots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	f, err := os.CreateTemp("", "eopds-book-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	n, err := io.Copy(f, io.LimitReader(contextReader{ctx, r}, MaxMetadataSource+1))
	if err != nil {
		return err
	}
	if n > MaxMetadataSource {
		return ErrMetadataTooLarge
	}
	return read(f)
}

func ReadMetadata(ctx context.Context, format string, r io.Reader, size int64) (meta.BookData, error) {
	format = strings.ToLower(strings.TrimPrefix(format, "."))
	if !HasMetadata(format) {
		return meta.BookData{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var data meta.BookData
	err := withFile(ctx, r, size, func(file *os.File) error {
		var err error
		data, _, err = inspect(ctx, file, format, true, false)
		return err
	})
	return data, err
}

func ExtractCover(ctx context.Context, format string, r io.Reader, size int64, withMetadata bool) (fb2.Cover, *meta.BookData, error) {
	format = strings.ToLower(strings.TrimPrefix(format, "."))
	if !HasCover(format) {
		return fb2.Cover{}, nil, fb2.ErrNoCover
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var cover fb2.Cover
	var data *meta.BookData
	err := withFile(ctx, r, size, func(file *os.File) error {
		// Document utilities read metadata separately from rendering. Keep
		// a successful result even when a page cannot be rendered, and do
		// not mark missing metadata as loaded after a failed command.
		if withMetadata && (format == "pdf" || format == "djvu" || format == "djv") {
			m, _, err := inspect(ctx, file, format, true, false)
			if err == nil {
				data = &m
			}
			withMetadata = false
		}
		m, c, err := inspect(ctx, file, format, withMetadata, true)
		cover = c
		if withMetadata && (err == nil || errors.Is(err, fb2.ErrNoCover)) {
			data = &m
		}
		return err
	})
	return cover, data, err
}

func inspect(ctx context.Context, file *os.File, format string, metadata, cover bool) (meta.BookData, fb2.Cover, error) {
	switch format {
	case "epub", "docx":
		info, err := file.Stat()
		if err != nil {
			return meta.BookData{}, fb2.Cover{}, err
		}
		zr, err := zip.NewReader(file, info.Size())
		if err != nil {
			return meta.BookData{}, fb2.Cover{}, err
		}
		if format == "epub" {
			return readEPUB(zr, cover)
		}
		return readDOCX(zr, cover)
	case "pdf", "djvu", "djv":
		return inspectDocument(ctx, file.Name(), format, metadata, cover)
	default:
		return meta.BookData{}, fb2.Cover{}, nil
	}
}

func readMember(zr *zip.Reader, name string, maximum int64) ([]byte, error) {
	if !filepath.IsLocal(name) || strings.Contains(name, "\\") {
		return nil, fmt.Errorf("invalid book member %q", name)
	}
	for _, f := range zr.File {
		if f.Name != name || f.FileInfo().IsDir() {
			continue
		}
		if f.UncompressedSize64 > uint64(maximum) {
			return nil, ErrMetadataTooLarge
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer r.Close()
		data, err := io.ReadAll(io.LimitReader(r, maximum+1))
		if err == nil && int64(len(data)) > maximum {
			err = ErrMetadataTooLarge
		}
		return data, err
	}
	return nil, os.ErrNotExist
}

func readXML(zr *zip.Reader, name string, dest any) error {
	data, err := readMember(zr, name, maxXML)
	if err != nil {
		return err
	}
	return charset.NewXMLDecoder(bytes.NewReader(data)).Decode(dest)
}

func text(s string) string { return strings.TrimSpace(s) }

func nonempty(values []string) []string {
	var out []string
	for _, value := range values {
		if value = text(value); value != "" {
			out = append(out, value)
		}
	}
	return out
}

func first(values []string) string {
	for _, v := range values {
		if v = text(v); v != "" {
			return v
		}
	}
	return ""
}

func date(s string) string {
	if len(s) >= 10 {
		if _, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return s[:10]
		}
	}
	return text(s)
}

// XML metadata can contain markup or escaped HTML. Decode both into text.
type markupText string

func (m *markupText) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	var b strings.Builder
	depth := 1
	for depth > 0 {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			b.Write(t)
		}
	}
	*m = markupText(text(b.String()))
	return nil
}
