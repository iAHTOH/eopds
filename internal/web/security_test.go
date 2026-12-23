package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Заголовки безопасности отдаются всем ответам, а номер для инлайновых
// скриптов в разметке совпадает с nonce в заголовке CSP.
func TestSecurityHeadersAndNonce(t *testing.T) {
	srv, _ := newTestServer(t)
	w := do(t, srv, http.MethodGet, "/login", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /login: %d", w.Code)
	}
	csp := w.Header().Get("Content-Security-Policy")
	if csp == "" {
		t.Fatal("нет заголовка Content-Security-Policy")
	}
	for _, want := range []string{"default-src 'self'", "frame-ancestors 'none'",
		"form-action 'self'", "base-uri 'self'", "object-src 'none'", "script-src 'self' 'nonce-"} {
		if !strings.Contains(csp, want) {
			t.Errorf("в CSP нет %q: %s", want, csp)
		}
	}
	// Инлайновые скрипты разрешены только по номеру: без 'unsafe-inline'.
	if strings.Contains(csp, "script-src 'self' 'unsafe-inline'") || !strings.Contains(csp, "nonce-") {
		t.Errorf("script-src без nonce: %s", csp)
	}
	nonce := csp[strings.Index(csp, "nonce-")+len("nonce-"):]
	nonce = nonce[:strings.IndexByte(nonce, '\'')]
	if nonce == "" {
		t.Fatal("пустой nonce в CSP")
	}
	if !strings.Contains(w.Body.String(), `nonce="`+nonce+`"`) {
		t.Errorf("в разметке нет nonce=%q", nonce)
	}
	// На втором запросе номер другой.
	w2 := do(t, srv, http.MethodGet, "/login", nil, nil)
	if strings.Contains(w2.Header().Get("Content-Security-Policy"), nonce) {
		t.Error("nonce повторяется между запросами")
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("нет X-Content-Type-Options: nosniff")
	}
	if w.Header().Get("X-Frame-Options") != "DENY" {
		t.Error("нет X-Frame-Options: DENY")
	}
	if w.Header().Get("Referrer-Policy") != "same-origin" {
		t.Error("нет Referrer-Policy: same-origin")
	}
}

// Инлайновых обработчиков в разметке не осталось: при CSP с nonce браузер
// их не выполнит, а подтверждения и автопереходы теперь на data-атрибутах.
func TestNoInlineEventHandlersInTemplates(t *testing.T) {
	srv, _ := newTestServer(t)
	// Статика и скрипт-обработчик data-атрибутов на месте.
	w := do(t, srv, http.MethodGet, "/login", nil, nil)
	body := w.Body.String()
	if strings.Contains(body, "onclick=") || strings.Contains(body, "onsubmit=") ||
		strings.Contains(body, "onchange=") || strings.Contains(body, "onerror=") {
		t.Error("в разметке остался инлайновый обработчик события")
	}
	if !strings.Contains(body, "/static/js/ui-guards.js") {
		t.Error("страница не подключает ui-guards.js")
	}
}

// Изменяющий запрос с чужого источника отклоняется, со своего и без
// заголовков (curl, OPDS) — пропускается.
func TestSameOriginRequest(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string]string
		want    bool
	}{
		{"чужой Origin", map[string]string{"Origin": "https://evil.example"}, false},
		{"Origin null", map[string]string{"Origin": "null"}, false},
		{"чужой Referer", map[string]string{"Referer": "https://evil.example/form"}, false},
		{"свой Origin", map[string]string{"Origin": "http://example.com"}, true},
		{"свой Referer", map[string]string{"Referer": "http://example.com/login"}, true},
		{"без заголовков", nil, true},
		{"X-Forwarded-Host", map[string]string{
			"Origin": "https://library.example.com", "X-Forwarded-Host": "library.example.com"}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// httptest.NewRequest ставит Host example.com.
			r := httptest.NewRequest(http.MethodPost, "/login", nil)
			for k, v := range c.headers {
				r.Header.Set(k, v)
			}
			if got := sameOriginRequest(r); got != c.want {
				t.Errorf("sameOriginRequest = %v, ожидалось %v", got, c.want)
			}
		})
	}
}

// Мастер установки: POST /install под проверкой источника (CSRF там нет).
func TestSameOriginGuardInstall(t *testing.T) {
	srv, _ := newTestServer(t)
	w := do(t, srv, http.MethodPost, "/install", url.Values{}, map[string]string{
		"Origin": "https://evil.example"})
	if w.Code != http.StatusForbidden {
		t.Fatalf("чужой Origin: код %d, ожидалась 403", w.Code)
	}
	// Со своего адреса запрос доходит до обработчика: 403 отдаёт уже он
	// сам (мастер установки уже пройден), но не охранник источника.
	own := do(t, srv, http.MethodPost, "/install", url.Values{}, map[string]string{
		"Origin": "http://example.com"})
	if own.Code == http.StatusForbidden && strings.Contains(own.Body.String(), "запрос") {
		t.Errorf("свой Origin отклонён охранником: %d", own.Code)
	}
}
