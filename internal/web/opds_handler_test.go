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

	"github.com/iAHTOH/eopds/internal/account/auth"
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

func TestOPDSCatalogFoldersAndOriginalFormats(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := t.Context()
	user, err := st.GetUserByUsername(ctx, "root")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetOPDSFormat(ctx, user.ID, "epub"); err != nil {
		t.Fatal(err)
	}
	for _, b := range []store.IngestBook{{RelPath: "Радио", Filename: "manual.pdf", Format: "pdf", Title: "Manual PDF"}, {RelPath: "Радио/2024", Filename: "issue.djvu", Format: "djvu", Title: "Issue DjVu"}, {RelPath: "Радио/2024", Filename: "notes.docx", Format: "docx", Title: "Notes DOCX"}} {
		if _, err := st.ImportBook(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	roots, err := st.ListRootCatalogs(ctx)
	if err != nil || len(roots) != 1 || roots[0].Name != "Радио" {
		t.Fatalf("roots: %+v %v", roots, err)
	}
	children, err := st.ListChildCatalogs(ctx, roots[0].ID)
	if err != nil || len(children) != 1 || children[0].Name != "2024" {
		t.Fatalf("children: %+v %v", children, err)
	}
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	rootURL := fmt.Sprintf("/opds/catalog/%d", roots[0].ID)
	childURL := fmt.Sprintf("/opds/catalog/%d", children[0].ID)
	for _, x := range []struct {
		url  string
		want []string
	}{
		{"/opds", []string{"/opds/catalogs"}},
		{"/opds/catalogs", []string{"Радио", rootURL}},
		{rootURL, []string{"2024", childURL, rootURL + "/books"}},
		{rootURL + "/books", []string{"Manual PDF", "application/pdf", "fmt=pdf"}},
		{childURL, []string{"Issue DjVu", "image/vnd.djvu", "fmt=djvu", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "fmt=docx"}},
		{childURL + "?format=json", []string{`"publications"`, "Issue DjVu", "image/vnd.djvu"}},
	} {
		w := do(t, srv, http.MethodGet, x.url, nil, hdr)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d", x.url, w.Code)
		}
		for _, want := range x.want {
			if !strings.Contains(w.Body.String(), want) {
				t.Fatalf("%s missing %s: %s", x.url, want, w.Body.String())
			}
		}
	}
	// Originals are delivered byte for byte, regardless of the reader's FB2 preference.
	dir := t.TempDir()
	original := []byte("original technical document")
	if err := os.WriteFile(filepath.Join(dir, "Doc.PDF"), original, 0600); err != nil {
		t.Fatal(err)
	}
	book, err := st.ImportBook(ctx, store.IngestBook{RelPath: ".", BookPath: "//" + dir, Filename: "Doc.PDF", Format: "pdf", Title: "Different display title"})
	if err != nil {
		t.Fatal(err)
	}
	w := do(t, srv, http.MethodGet, fmt.Sprintf("/library/book/%d/download?fmt=pdf", book.BookID), nil, hdr)
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), original) || w.Header().Get("Content-Type") != "application/pdf" || !strings.Contains(w.Header().Get("Content-Disposition"), "Doc.PDF") {
		t.Fatalf("original download: %d %v %q", w.Code, w.Header(), w.Body.String())
	}
}

// OPDS не раскрывает книги с restricted пользователю без права, а ответы
// помечены как приватные и с Vary по Accept/Authorization/Cookie.
func TestOPDSRestrictedFilteringAndCacheHeaders(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	public, err := st.ImportBook(ctx, store.IngestBook{
		RelPath: ".", Filename: "public.fb2", Format: "fb2", Title: "OPDSFilter Public",
	})
	if err != nil {
		t.Fatal(err)
	}
	restricted, err := st.ImportBook(ctx, store.IngestBook{
		RelPath: ".", Filename: "restricted.fb2", Format: "fb2", Title: "OPDSFilter Restricted", Restricted: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := auth.HashPassword("password")
	readerID := createUserWithEmail(t, st, "reader", "reader@example.com", hash)
	if _, err := st.(*store.DBStore).DB().ExecContext(ctx, "UPDATE users SET allow_adult = 0 WHERE id = ?", readerID); err != nil {
		t.Fatal(err)
	}
	readerHdr := map[string]string{"Authorization": "Basic " + basicAuth("reader", "password")}
	adminHeader := adminHdr()
	restrictedLink := fmt.Sprintf("/library/book/%d/download", restricted.BookID)
	for _, route := range []string{"/opds/new", "/opds/books", "/opds/search?q=OPDSFilter"} {
		for _, tc := range []struct {
			name    string
			hdr     map[string]string
			canView bool
		}{
			{"reader", readerHdr, false},
			{"admin", adminHeader, true},
		} {
			w := do(t, srv, http.MethodGet, route, nil, tc.hdr)
			if w.Code != http.StatusOK {
				t.Fatalf("%s (%s): HTTP %d", route, tc.name, w.Code)
			}
			body := w.Body.String()
			if !strings.Contains(body, "OPDSFilter Public") {
				t.Fatalf("%s (%s): обычная книга отсутствует в выдаче", route, tc.name)
			}
			cc := w.Header().Get("Cache-Control")
			if !strings.Contains(cc, "private") || (!strings.Contains(cc, "no-store") && !strings.Contains(cc, "no-cache")) {
				t.Fatalf("%s (%s): Cache-Control = %q", route, tc.name, cc)
			}
			vary := w.Header().Get("Vary")
			for _, item := range []string{"Accept", "Authorization", "Cookie"} {
				if !strings.Contains(vary, item) {
					t.Fatalf("%s (%s): Vary = %q, нет %s", route, tc.name, vary, item)
				}
			}
			hasRestricted := strings.Contains(body, "OPDSFilter Restricted")
			if tc.canView {
				if !hasRestricted {
					t.Fatalf("%s (%s): ограниченная книга должна быть видна", route, tc.name)
				}
			} else if hasRestricted || strings.Contains(body, restrictedLink) {
				t.Fatalf("%s (%s): ограниченная книга утекла в OPDS", route, tc.name)
			}
		}
	}
	publicLink := fmt.Sprintf("/library/book/%d/download", public.BookID)
	if w := do(t, srv, http.MethodGet, "/opds/new", nil, readerHdr); !strings.Contains(w.Body.String(), publicLink) {
		t.Fatal("ссылка на обычную книгу должна присутствовать")
	}
}
