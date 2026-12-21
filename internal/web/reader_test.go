package web

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/store"
)

func TestDocumentReaderRoutes(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	dir := t.TempDir()
	contents := []byte("0123456789")
	if err := os.WriteFile(filepath.Join(dir, "manual.pdf"), contents, 0600); err != nil {
		t.Fatal(err)
	}
	archive, err := os.Create(filepath.Join(dir, "books.zip"))
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(archive)
	entry, err := zw.Create("nested/novel.epub")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = entry.Write(contents); err != nil {
		t.Fatal(err)
	}
	if err = zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err = archive.Close(); err != nil {
		t.Fatal(err)
	}
	for _, b := range []store.IngestBook{
		{BookPath: "//" + dir, RelPath: ".", Filename: "manual.pdf", Format: "pdf", Title: "Manual", Restricted: true},
		{BookPath: "//" + filepath.Join(dir, "books.zip"), RelPath: "books.zip", Filename: "nested/novel.epub", Format: "epub", Title: "Novel"},
		{BookPath: "//" + dir, RelPath: ".", Filename: "notes.docx", Format: "docx", Title: "Notes"},
	} {
		book, err := st.ImportBook(ctx, b)
		if err != nil {
			t.Fatal(err)
		}
		path := fmt.Sprintf("/library/book/%d", book.BookID)
		hdr := adminHdr()
		card := do(t, srv, http.MethodGet, path, nil, hdr)
		read := do(t, srv, http.MethodGet, path+"/read", nil, hdr)
		if b.Format == "docx" {
			if read.Code != http.StatusSeeOther || strings.Contains(card.Body.String(), `href="`+path+`/read"`) {
				t.Fatalf("unsupported format reader: %d", read.Code)
			}
			continue
		}
		if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), `data-kind="`+b.Format+`"`) ||
			!strings.Contains(card.Body.String(), `href="`+path+`/read"`) {
			t.Fatalf("%s reader: %d", b.Format, read.Code)
		}
		source := path + "/reader/source"
		if got := do(t, srv, http.MethodGet, source, nil, nil); got.Code != http.StatusSeeOther {
			t.Fatalf("guest source status: %d", got.Code)
		}
		if b.Restricted {
			uid := seedPeer(t, st, "documentreader")
			if _, err := st.(*store.DBStore).DB().ExecContext(ctx, "UPDATE users SET allow_adult = 0 WHERE id = ?", uid); err != nil {
				t.Fatal(err)
			}
			other := map[string]string{"Authorization": "Basic " + basicAuth("documentreader", "password")}
			for _, endpoint := range []string{source, path + "/read"} {
				if got := do(t, srv, http.MethodGet, endpoint, nil, other); got.Code != http.StatusForbidden {
					t.Fatalf("restricted reader %s: %d", endpoint, got.Code)
				}
			}
		}
		hdr["Range"] = "bytes=2-5"
		response := do(t, srv, http.MethodGet, source, nil, hdr)
		if b.Format == "pdf" {
			if response.Code != http.StatusPartialContent || response.Body.String() != "2345" || response.Header().Get("Content-Range") != "bytes 2-5/10" {
				t.Fatalf("PDF range: %d %q %v", response.Code, response.Body.String(), response.Header())
			}
		} else if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), contents) || response.Header().Get("Accept-Ranges") != "" {
			t.Fatalf("ZIP stream: %d %q %v", response.Code, response.Body.String(), response.Header())
		}
		delete(hdr, "Range")
		position := "page:7"
		if b.Format == "epub" {
			position = "epubcfi(/6/2[chapter]!/4/2/2/1:19[" + strings.Repeat("a", 100) + "])"
		}
		if saved := do(t, srv, http.MethodPost, path+"/progress", url.Values{"position": {position}}, hdr); saved.Code != http.StatusNoContent {
			t.Fatalf("save position: %d", saved.Code)
		}
		if restored := do(t, srv, http.MethodGet, path+"/read", nil, hdr); !strings.Contains(restored.Body.String(), position) {
			t.Fatal("reading position was not restored")
		}
	}
}

func TestParsePercent(t *testing.T) {
	cases := map[string]float64{
		"":              0,
		"percent:":      0,
		"percent:0":     0,
		"percent:12.5":  12.5,
		"percent:100":   100,
		"percent:101":   0, // вне диапазона
		"percent:-5":    0,
		"percent:abc":   0,
		"position:12.5": 0, // не наш формат
	}
	for in, want := range cases {
		if got := parsePercent(in); got != want {
			t.Errorf("parsePercent(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestReadLimit(t *testing.T) {
	s, err := readLimit(strings.NewReader("hello"), 10)
	if err != nil || s != "hello" {
		t.Fatalf("readLimit ok-case: %q, %v", s, err)
	}
	if _, err := readLimit(strings.NewReader("0123456789"), 5); err != errTooLarge {
		t.Fatalf("readLimit too-large: ожидалась errTooLarge, получено %v", err)
	}
}

func TestReaderTemplateParses(t *testing.T) {
	tmpl := template.New("reader").Funcs(addCSRF(template.FuncMap{
		"T":        func(k string) string { return k },
		"langName": langName,
		"langCode": langCode,
		"roleName": roleName,
		"kb":       func(n int64) string { return "0" },
		"trim":     func(s string, n int) string { return s },
		"initial":  greetingInitial,
	}))
	if _, err := tmpl.ParseFS(templatesFS,
		"templates/layout.html", "templates/chrome.html", "templates/reader.html"); err != nil {
		t.Fatalf("parse: %v", err)
	}

	data := map[string]any{
		"Book":         store.LibraryBook{ID: 42, Title: "Книга", Format: "fb2"},
		"ReaderMode":   true,
		"StartPercent": 12.5,
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		t.Fatalf("execute: %v", err)
	}
	html := buf.String()
	for _, want := range []string{
		`<body class="reader-page">`,
		`class="reader-viewport"`,
		`id="reader-body"`,
		`data-book-id="42"`,
		`data-start="12.50"`,
		`id="page-jump" aria-haspopup="dialog" aria-controls="page-dialog"`,
		`<form method="dialog" id="page-jump-form">`,
		`id="page-number" type="number" inputmode="numeric"`,
		`/html`,
		`/progress`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("в шаблоне читалки нет %q:\n%s", want, html)
		}
	}
}

// TestReaderPDFKeepsStreaming: читалка PDF не должна отключать потоковое
// чтение файла. С disableStream: true PDF.js сначала скачивает весь PDF
// (книга на 100 МБ открывается минутами), поэтому читатель получает только
// первую страницу после полной загрузки.
func TestReaderPDFKeepsStreaming(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("static", "js", "reader-documents.js"))
	if err != nil {
		t.Fatalf("reader script: %v", err)
	}
	script := string(src)
	if strings.Contains(script, "disableStream: true") {
		t.Fatal("reader-documents.js отключает потоковое чтение PDF: большие книги не открываются")
	}
	if !strings.Contains(script, "disableAutoFetch: true") {
		t.Fatal("reader-documents.js не отключает фоновую загрузку всего PDF")
	}
}

// TestReaderDocumentWheelNavigation: в читалке документов колесо мыши должно
// перелистывать страницы, как в FB2-читалке. Иначе на PDF остаётся только
// прыжок по номеру страницы.
func TestReaderDocumentWheelNavigation(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("static", "js", "reader-documents.js"))
	if err != nil {
		t.Fatalf("reader script: %v", err)
	}
	if !strings.Contains(string(src), "addEventListener('wheel'") {
		t.Fatal("reader-documents.js не обрабатывает колесо мыши")
	}
	// При масштабе 1 страница должна вписываться в окно целиком, иначе
	// колесо сначала прокручивает страницу и листает только у её края.
	if !strings.Contains(string(src), "scrollBox.clientHeight * aspect") {
		t.Fatal("reader-documents.js не вписывает страницу в окно по высоте")
	}
	// Читалку чаще открывают с телефона: листание свайпом обязательно.
	for _, event := range []string{"'touchstart'", "'touchend'"} {
		if !strings.Contains(string(src), event) {
			t.Fatalf("reader-documents.js не листает свайпом: нет обработчика %s", event)
		}
	}
}
