package web

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/store"
)

// Скрипт переключателя пароля должен получать непустой CSP nonce на всех
// страницах, где он подключается, а ключи переводов — не показываться сырыми.
func TestPasswordToggleTemplateNonceAndTranslations(t *testing.T) {
	srv, _ := newTestServer(t)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	scriptRE := regexp.MustCompile(`(?s)<script nonce="([^"]+)">\s*\(function \(\) \{\s*document\.querySelectorAll\('\[data-pw-toggle\]'\)`)
	for _, target := range []string{"/settings?sec=mail&lang=ru", "/settings/profile?lang=ru"} {
		w := do(t, srv, http.MethodGet, target, nil, hdr)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d", target, w.Code)
		}
		body := w.Body.String()
		m := scriptRE.FindStringSubmatch(body)
		if len(m) < 2 || m[1] == "" {
			t.Fatalf("%s: inline pw_toggle_script без nonce", target)
		}
		if strings.Contains(body, `nonce=""`) {
			t.Fatalf("%s: найден пустой nonce", target)
		}
		for _, raw := range []string{"login.show_password", "login.hide_password"} {
			if strings.Contains(body, raw) {
				t.Fatalf("%s: показан сырой ключ %q", target, raw)
			}
		}
	}
	for _, lang := range []string{"ru", "en"} {
		w := do(t, srv, http.MethodGet, "/login?lang="+lang, nil, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("/login?lang=%s: HTTP %d", lang, w.Code)
		}
		for _, raw := range []string{"login.show_password", "login.hide_password"} {
			if strings.Contains(w.Body.String(), raw) {
				t.Fatalf("/login?lang=%s: показан сырой ключ %q", lang, raw)
			}
		}
	}
}

// {time}/{count} в переводах почты должны подставляться через printfMsg.
func TestMailStatusPlaceholdersFormatted(t *testing.T) {
	srv, st := newTestServer(t)
	if err := st.SaveMailSettings(t.Context(), store.MailSettings{
		Enabled:    true,
		Host:       "smtp.example.com",
		Port:       587,
		Security:   "starttls",
		FromAddr:   "lib@example.com",
		VerifiedAt: time.Date(2026, 12, 26, 18, 13, 4, 0, time.UTC).UnixMilli(),
		VerifyMsg:  "ok",
	}, 0); err != nil {
		t.Fatalf("SaveMailSettings: %v", err)
	}
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	w := do(t, srv, http.MethodGet, "/settings?sec=mail&lang=ru", nil, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("HTTP %d", w.Code)
	}
	body := w.Body.String()
	for _, bad := range []string{"{time}", "{count}", "последняя проверка: %s", "Последние %s"} {
		if strings.Contains(body, bad) {
			t.Fatalf("в странице почты остался неподставленный плейсхолдер %q", bad)
		}
	}
}

// Книга без обложки получает штатную заглушку, а не 404.
func TestBookCoverPlaceholderInsteadOf404(t *testing.T) {
	srv, st := newTestServer(t)
	res, err := st.ImportBook(t.Context(), store.IngestBook{
		RelPath: ".", Filename: "nocover.fb2", Format: "fb2", Title: "No cover",
	})
	if err != nil {
		t.Fatalf("ImportBook: %v", err)
	}
	w := do(t, srv, http.MethodGet, fmt.Sprintf("/library/book/%d/cover?size=thumb", res.BookID), nil, nil)
	if w.Code == http.StatusNotFound {
		t.Fatal("обложка отсутствующей книги не должна отдавать 404")
	}
	if w.Code == http.StatusNoContent {
		return
	}
	if w.Code != http.StatusOK {
		t.Fatalf("ожидался 200/204, получен %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "image/webp" {
		t.Fatalf("Content-Type = %q, ожидался image/webp", ct)
	}
	if w.Body.Len() == 0 {
		t.Fatal("заглушка обложки пустая")
	}
}
