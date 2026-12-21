package bookformat

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/iAHTOH/eopds/internal/media/fb2"
	meta "github.com/iAHTOH/eopds/internal/media/metadata"
	_ "golang.org/x/image/tiff"
	"golang.org/x/net/html"
)

func stripMarkup(s string) string {
	z := html.NewTokenizer(strings.NewReader(s))
	var b strings.Builder
	for {
		switch z.Next() {
		case html.ErrorToken:
			return strings.TrimSpace(b.String())
		case html.TextToken:
			b.Write(z.Text())
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			b.WriteByte(' ')
		}
	}
}

type limitedOutput struct {
	bytes.Buffer
	remaining int
}

func (w *limitedOutput) Write(p []byte) (int, error) {
	if len(p) > w.remaining {
		return 0, fmt.Errorf("book utility output exceeds size limit")
	}
	w.remaining -= len(p)
	return w.Buffer.Write(p)
}

var documentSlots = make(chan struct{}, min(4, max(1, runtime.GOMAXPROCS(0))))

func documentCommand(ctx context.Context, maximum int, name string, args ...string) ([]byte, error) {
	select {
	case documentSlots <- struct{}{}:
		defer func() { <-documentSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C.UTF-8", "TMPDIR=" + os.TempDir()}
	output := &limitedOutput{remaining: maximum}
	cmd.Stdout = output
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}

func inspectDocument(ctx context.Context, filename, format string, wantMetadata, wantCover bool) (meta.BookData, fb2.Cover, error) {
	file, err := filepath.Abs(filename)
	if err != nil {
		return meta.BookData{}, fb2.Cover{}, err
	}
	var m meta.BookData
	var metadataErr error
	if wantMetadata {
		var raw []byte
		if format == "pdf" {
			raw, metadataErr = documentCommand(ctx, maxXML, "pdfinfo", "-enc", "UTF-8", "-isodates", file)
			if metadataErr == nil {
				m = parsePDFInfo(string(raw))
			}
		} else {
			raw, metadataErr = documentCommand(ctx, maxXML, "djvused", "-u", "-e", "select 1; print-meta", file)
			if metadataErr == nil {
				m = parseDjVuInfo(string(raw))
			}
		}
	}
	if !wantCover {
		return m, fb2.Cover{}, metadataErr
	}
	var raw []byte
	if format == "pdf" {
		raw, err = documentCommand(ctx, maxCover, "pdftoppm", "-f", "1", "-l", "1", "-singlefile", "-scale-to", "600", "-jpeg", file)
		if err == nil && len(raw) > 0 {
			return m, fb2.Cover{Data: raw, ContentType: "image/jpeg"}, nil
		}
	} else {
		raw, err = renderDjVu(ctx, file)
		if err == nil {
			cfg, _, decodeErr := image.DecodeConfig(bytes.NewReader(raw))
			if decodeErr == nil && cfg.Width > 0 && cfg.Width <= 400 && cfg.Height > 0 && cfg.Height <= 600 {
				img, _, decodeErr := image.Decode(bytes.NewReader(raw))
				if decodeErr == nil {
					var out bytes.Buffer
					if jpeg.Encode(&out, img, &jpeg.Options{Quality: 85}) == nil {
						return m, fb2.Cover{Data: out.Bytes(), ContentType: "image/jpeg"}, nil
					}
				}
			}
		}
	}
	if err != nil {
		return m, fb2.Cover{}, err
	}
	return m, fb2.Cover{}, fb2.ErrNoCover
}

func renderDjVu(ctx context.Context, file string) ([]byte, error) {
	// TIFF output must be seekable for ddjvu.
	out, err := os.CreateTemp("", "eopds-cover-*.tiff")
	if err != nil {
		return nil, err
	}
	name := out.Name()
	defer os.Remove(name)
	if err = out.Close(); err != nil {
		return nil, err
	}
	if _, err = documentCommand(ctx, maxCover, "ddjvu", "-format=tiff", "-page=1", "-size=400x600", file, name); err != nil {
		return nil, err
	}
	r, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, maxCover+1))
	if err == nil && len(data) > maxCover {
		err = ErrMetadataTooLarge
	}
	return data, err
}

func parsePDFInfo(raw string) meta.BookData {
	var data meta.BookData
	for _, line := range strings.Split(raw, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = text(value)
		switch key {
		case "Title":
			data.Title = value
		case "Author":
			data.Authors = nonempty([]string{value})
		case "Subject":
			data.Annotation = value
		case "CreationDate":
			data.DocDate = date(value)
		}
	}
	return data
}

func parseDjVuInfo(raw string) meta.BookData {
	var data meta.BookData
	for _, line := range strings.Split(raw, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok {
			key, value, ok = strings.Cut(strings.TrimSpace(line), " ")
		}
		if !ok {
			continue
		}
		value = text(value)
		if decoded, err := strconv.Unquote(value); err == nil {
			value = decoded
		} else {
			value = strings.Trim(value, `"`)
		}
		switch strings.ToLower(key) {
		case "title":
			data.Title = value
		case "author":
			data.Authors = nonempty([]string{value})
		case "description", "subject":
			if data.Annotation == "" {
				data.Annotation = value
			}
		case "date", "creationdate":
			data.DocDate = date(value)
		case "language":
			data.Lang = value
		}
	}
	return data
}
