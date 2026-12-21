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
	"time"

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
		raw, err = renderDjVuJPEG(ctx, file, 1, 400, 600)
		if err == nil {
			return m, fb2.Cover{Data: raw, ContentType: "image/jpeg"}, nil
		}
	}
	if err != nil {
		return m, fb2.Cover{}, err
	}
	return m, fb2.Cover{}, fb2.ErrNoCover
}

func renderDjVuJPEG(ctx context.Context, file string, page, width, height int) ([]byte, error) {
	raw, err := renderDjVu(ctx, file, page, width, height)
	if err != nil {
		return nil, err
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Width > width || cfg.Height <= 0 || cfg.Height > height {
		return nil, fmt.Errorf("invalid DjVu page dimensions")
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err = jpeg.Encode(&out, img, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func renderDjVu(ctx context.Context, file string, page, width, height int) ([]byte, error) {
	file, err := filepath.Abs(file)
	if err != nil {
		return nil, err
	}
	// TIFF output must be seekable for ddjvu.
	out, err := os.CreateTemp("", "eopds-djvu-*.tiff")
	if err != nil {
		return nil, err
	}
	name := out.Name()
	defer os.Remove(name)
	if err = out.Close(); err != nil {
		return nil, err
	}
	if _, err = documentCommand(ctx, maxCover, "ddjvu", "-format=tiff", "-page="+strconv.Itoa(page), fmt.Sprintf("-size=%dx%d", width, height), file, name); err != nil {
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

// DjVuPageCount reads the document directory without decoding its pages.
func DjVuPageCount(ctx context.Context, r io.Reader, size int64) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var pages int
	err := withFile(ctx, r, size, func(file *os.File) error {
		name, err := filepath.Abs(file.Name())
		if err != nil {
			return err
		}
		raw, err := documentCommand(ctx, 1024, "djvused", "-e", "n", name)
		if err != nil {
			return err
		}
		pages, err = strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil || pages < 1 {
			return fmt.Errorf("invalid DjVu page count")
		}
		return nil
	})
	return pages, err
}

// DjVuPage renders a single page at a bounded resolution suitable for zooming.
func DjVuPage(ctx context.Context, r io.Reader, size int64, page int) ([]byte, error) {
	if page < 1 {
		return nil, fmt.Errorf("invalid DjVu page number")
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var data []byte
	err := withFile(ctx, r, size, func(file *os.File) error {
		var err error
		data, err = renderDjVuJPEG(ctx, file.Name(), page, 1600, 2400)
		return err
	})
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
