package web

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/store"
)

func TestOPDSWantJSON(t *testing.T) {
	cases := []struct {
		path   string
		query  string
		accept string
		want   bool
	}{
		{"/opds", "", "", false},                                            // по умолчанию Atom
		{"/opds", "?format=json", "", true},                                 // явный json
		{"/opds", "?format=atom", "", false},                                // явный atom
		{"/opds", "", "application/opds+json", true},                        // Accept opds+json
		{"/opds", "", "application/atom+xml", false},                        // Accept atom
		{"/opds", "", "application/opds+json, application/atom+xml", false}, // оба → Atom
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", c.path+c.query, nil)
		if c.accept != "" {
			r.Header.Set("Accept", c.accept)
		}
		if got := opdsWantJSON(r); got != c.want {
			t.Errorf("opdsWantJSON(%q,%q,Accept=%q) = %v, want %v",
				c.path, c.query, c.accept, got, c.want)
		}
	}
}

func TestMimeForFormat(t *testing.T) {
	cases := map[string]string{
		"fb2":  "application/x-fictionbook+xml",
		"epub": "application/epub+zip",
		"pdf":  "application/pdf",
		"txt":  "text/plain",
		"xyz":  "application/octet-stream",
	}
	for in, want := range cases {
		if got := mimeForFormat(in); got != want {
			t.Errorf("mimeForFormat(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOPDSProfileDownloadFormat(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	const baseURL = "https://library.example.com"
	if err := st.SetSetting(ctx, settingBaseURL, baseURL, 0); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	const fb2 = `<FictionBook><description><title-info><book-title>OPDS Format Check</book-title>
<author><first-name>Test</first-name><last-name>Author</last-name></author><lang>en</lang></title-info></description>
<body><section><title><p>Chapter 1</p></title><p>Sample text.</p></section></body></FictionBook>`
	if err := os.WriteFile(filepath.Join(dir, "check.fb2"), []byte(fb2), 0o600); err != nil {
		t.Fatal(err)
	}
	book, err := st.ImportBook(ctx, store.IngestBook{
		BookPath: "//" + dir, RelPath: ".", Filename: "check.fb2", Format: "fb2", Title: "OPDS Format Check",
	})
	if err != nil {
		t.Fatal(err)
	}
	pdf, err := st.ImportBook(ctx, store.IngestBook{
		BookPath: "//" + dir, RelPath: ".", Filename: "check.pdf", Format: "pdf", Title: "OPDS PDF",
	})
	if err != nil {
		t.Fatal(err)
	}

	hdr := adminHdr()
	profile := do(t, srv, http.MethodGet, "/settings/profile", nil, hdr)
	if profile.Code != http.StatusOK || !strings.Contains(profile.Body.String(), baseURL+"/opds") {
		t.Fatalf("profile status=%d, expected URL %s/opds", profile.Code, baseURL)
	}
	bookLink := fmt.Sprintf("/library/book/%d/download?fmt=", book.BookID)
	pdfLink := fmt.Sprintf("/library/book/%d/download?fmt=pdf", pdf.BookID)
	defaultFeed := do(t, srv, http.MethodGet, "/opds/new", nil, hdr)
	for _, format := range []string{"fb2", "fb2%2Bzip", "epub"} {
		if !strings.Contains(defaultFeed.Body.String(), bookLink+format+`"`) {
			t.Fatalf("default OPDS feed missing %s", format)
		}
	}

	w := do(t, srv, http.MethodPost, "/settings/profile/opds", url.Values{"opds_format": {"epub2"}}, hdr)
	if w.Code != http.StatusSeeOther || !hasFlash(w.Result(), "profile-opds", "ok", "profile.opds_saved") {
		t.Fatalf("save OPDS format status=%d", w.Code)
	}
	for _, route := range []string{"/opds/new", "/opds/books?format=json", "/opds/search?q=Format+Check"} {
		feed := do(t, srv, http.MethodGet, route, nil, hdr)
		body := feed.Body.String()
		if feed.Code != http.StatusOK || !strings.Contains(body, bookLink+`epub2"`) ||
			strings.Contains(body, bookLink+`fb2"`) || strings.Contains(body, bookLink+`epub"`) {
			t.Fatalf("%s: wrong acquisition links in OPDS feed, HTTP %d", route, feed.Code)
		}
		if route != "/opds/search?q=Format+Check" && !strings.Contains(body, pdfLink) {
			t.Fatalf("%s: original PDF link missing from OPDS feed", route)
		}
	}
	download := do(t, srv, http.MethodGet, bookLink+"epub2", nil, hdr)
	if download.Code != http.StatusOK || download.Header().Get("Content-Type") != "application/epub+zip" {
		t.Fatalf("EPUB download status=%d, MIME=%q", download.Code, download.Header().Get("Content-Type"))
	}
	if _, err := zip.NewReader(bytes.NewReader(download.Body.Bytes()), int64(download.Body.Len())); err != nil {
		t.Fatalf("download is not a valid EPUB archive: %v", err)
	}
}
