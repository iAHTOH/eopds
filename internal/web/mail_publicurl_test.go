package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/account/auth"
	"github.com/iAHTOH/eopds/internal/comms/mail"
	"github.com/iAHTOH/eopds/internal/store"
)

// adminHdr — Basic-авторизация root-администратора (CSRF для Basic не нужен).
func adminHdr() map[string]string {
	return map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
}

// normalizePublicURL: каноничный вид и отказы.
func TestNormalizePublicURL(t *testing.T) {
	good := []struct{ in, want string }{
		{"", ""},
		{"   ", ""},
		{"https://library.example.com", "https://library.example.com"},
		{"https://library.example.com/", "https://library.example.com"},
		{"  https://library.example.com/  ", "https://library.example.com"},
		{"https://Library.Example.com", "https://Library.Example.com"},
		{"http://192.168.1.10:8080", "http://192.168.1.10:8080"},
		{"https://example.com/lib/", "https://example.com/lib"},
	}
	for _, c := range good {
		got, err := normalizePublicURL(c.in)
		if err != nil {
			t.Errorf("%q: неожиданная ошибка: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("%q: получено %q, ожидалось %q", c.in, got, c.want)
		}
	}

	bad := []string{
		"library.example.com",       // без схемы
		"ftp://library.example.com", // не http(s)
		"https://",                  // без хоста
		"https://example.com/?a=1",  // query
		"https://example.com/?",
		"https://user:password@example.com",
		"https://example.com/#top", // fragment
		"https://exa mple.com",     // пробел внутри
		"javascript:alert(1)",      // не тот протокол
	}
	for _, c := range bad {
		if got, err := normalizePublicURL(c); err == nil {
			t.Errorf("%q: ожидалась ошибка, получено %q", c, got)
		}
	}
}

func TestSaveBaseURL(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	const previous = "https://previous.example.com"
	if err := st.SetSetting(ctx, "mail.public_url", previous, 0); err != nil {
		t.Fatal(err)
	}
	general := "/settings?sec=general"
	w := do(t, srv, http.MethodGet, general, nil, adminHdr())
	if !strings.Contains(w.Body.String(), `name="public_url" type="url" value="`+previous+`"`) {
		t.Fatal("address from existing installation missing in general settings")
	}
	cases := []struct {
		submitted, stored, flashKind, flashKey string
	}{
		{"not-a-url", previous, "err", "general.base_url_invalid"},
		{"https://library.example.com/", "https://library.example.com", "ok", "general.base_url_saved"},
		{"", "", "ok", "general.base_url_saved"},
	}
	for _, tc := range cases {
		w = do(t, srv, http.MethodPost, "/settings/general/base-url", url.Values{"public_url": {tc.submitted}}, adminHdr())
		if w.Code != http.StatusSeeOther || !hasFlash(w.Result(), "base-url", tc.flashKind, tc.flashKey) {
			t.Fatalf("save %q: status=%d, flash=%q", tc.submitted, w.Code, w.Header().Get("Set-Cookie"))
		}
		if got, err := st.GetSetting(ctx, settingBaseURL); err != nil || got != tc.stored {
			t.Fatalf("saved URL = %q, err=%v, want %q", got, err, tc.stored)
		}
	}
}

func TestSaveMailKeepsBaseURL(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	const address = "https://library.example.com"
	if err := st.SetSetting(ctx, settingBaseURL, address, 0); err != nil {
		t.Fatal(err)
	}
	w := do(t, srv, http.MethodPost, "/settings/mail", url.Values{
		"host": {"smtp.example.com"}, "port": {"587"}, "security": {"starttls"}, "from_addr": {"lib@example.com"},
	}, adminHdr())
	if w.Code != http.StatusSeeOther {
		t.Fatalf("save SMTP: %d", w.Code)
	}
	if got, err := st.GetSetting(ctx, settingBaseURL); err != nil || got != address {
		t.Fatalf("SMTP update changed the base URL: %q, err=%v", got, err)
	}
}

// Ссылка в письме сброса начинается с публичного адреса, а не с хоста запроса.
func TestResetLinkUsesPublicURL(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	rec := newRecordingSender()
	srv.mail.setSender(rec)
	srv.mailCheck = newStubChecker(t)
	srv.resetByEmail.Reset()
	srv.resetByIP.Reset()

	hash, _ := auth.HashPassword("password")
	createUserWithEmail(t, st, "reader", "reader@example.com", hash)
	if err := st.SaveMailSettings(ctx, store.MailSettings{
		Enabled: true, Host: "smtp.example.com", Port: 587, Security: "starttls",
		FromAddr: "lib@example.com",
	}, 0); err != nil {
		t.Fatalf("mail settings: %v", err)
	}
	if err := st.SetSetting(ctx, settingBaseURL, "https://library.example.com", 0); err != nil {
		t.Fatalf("set public url: %v", err)
	}

	csrf := getCSRF(t, srv, "/reset", nil)
	w := doWithCookies(t, srv, http.MethodPost, "/reset",
		url.Values{"email": {"reader@example.com"}}, csrfHdr(csrf), csrfCookieHTTP(csrf))
	if w.Code != http.StatusSeeOther {
		t.Fatalf("reset submit: %d", w.Code)
	}
	waitFor(t, 2*time.Second, func() bool { _, ok := rec.last(); return ok })
	msg, _ := rec.last()
	if msg.Template != mail.TemplatePasswordReset {
		t.Fatalf("неожиданное письмо: %+v", msg)
	}
	if !strings.Contains(msg.Text, "https://library.example.com/reset/confirm?token=") {
		t.Fatalf("ссылка не использует публичный адрес:\n%s", msg.Text)
	}
}

// Без публичного адреса ссылка строится по хосту запроса (прежнее поведение).
func TestResetBaseURLFallsBackToRequestHost(t *testing.T) {
	srv, _ := newTestServer(t)
	r := httptest.NewRequest(http.MethodGet, "/reset", nil)
	if base := srv.requestBaseURL(r); base != "http://example.com" {
		t.Fatalf("ожидался хост запроса, получен %q", base)
	}
}
