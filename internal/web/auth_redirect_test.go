package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestSafeNextPath(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"", "/"},
		{"/", "/"},
		{"/library", "/library"},
		{"/library/book/1?x=1#top", "/library/book/1?x=1#top"},
		{"//evil.example", "/"},
		{"/\\evil.example", "/"},
		{"/%5cevil.example", "/"},
		{"/%2f%2fevil.example", "/"},
		{"https://evil.example/path", "/"},
		{"//evil.example/path", "/"},
		{"javascript:alert(1)", "/"},
		{"/\tevil", "/"},
		{"/library\nLocation: https://evil.example", "/"},
	}
	for _, c := range cases {
		if got := safeNextPath(c.in); got != c.want {
			t.Errorf("safeNextPath(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// Успешный вход с next=/\evil.example не должен уводить на внешний сайт.
func TestLoginRejectsBackslashOpenRedirect(t *testing.T) {
	srv, _ := newTestServer(t)
	csrf := getCSRF(t, srv, "/login", nil)
	form := url.Values{
		"username":    {"root"},
		"password":    {"password"},
		"next":        {"/\\evil.example"},
		csrfFormField: {csrf},
	}
	r := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set(csrfHeaderName, csrf)
	r.AddCookie(csrfCookieHTTP(csrf))
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("login: %d %s", w.Code, w.Body.String())
	}
	if loc := w.Header().Get("Location"); loc != "/" {
		t.Fatalf("небезопасный редирект после входа: %q", loc)
	}
}

// Разрешённый локальный next сохраняется после входа.
func TestLoginKeepsSafeNextPath(t *testing.T) {
	srv, _ := newTestServer(t)
	csrf := getCSRF(t, srv, "/login?next=/library", nil)
	form := url.Values{
		"username":    {"root"},
		"password":    {"password"},
		"next":        {"/library/book/1?x=1"},
		csrfFormField: {csrf},
	}
	r := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set(csrfHeaderName, csrf)
	r.AddCookie(csrfCookieHTTP(csrf))
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/library/book/1?x=1" {
		t.Fatalf("login redirect = %d %q", w.Code, w.Header().Get("Location"))
	}
}
