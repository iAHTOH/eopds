package web

import (
	"net/http"
	"strings"
	"testing"
)

// TestScanCancelJSFieldNameMatchesServer — JS кнопки «Остановить» обязан
// отправлять CSRF под тем же именем, что проверяет сервер (csrfFormField).
//
// Регрессия из 0.1.20: в скрипте стояло body.set('csrf_token', ...), сервер
// ждал "_csrf", запрос отклонялся с «csrf: токен не совпал», и кнопка
// молча ничего не делала.
func TestScanCancelJSFieldNameMatchesServer(t *testing.T) {
	srv, _ := newTestServer(t)
	_, sess, csrfC := adminSession(t, srv)
	w := doWithCookies(t, srv, http.MethodGet, "/settings?sec=scan", nil, nil, sess, csrfC)
	html := w.Body.String()

	i := strings.Index(html, "/scan/cancel")
	if i < 0 {
		t.Fatalf("на странице нет вызова /scan/cancel")
	}
	lo := i - 1200
	if lo < 0 {
		lo = 0
	}
	hi := i + 600
	if hi > len(html) {
		hi = len(html)
	}
	chunk := html[lo:hi]

	if !strings.Contains(chunk, "'"+csrfFormField+"'") && !strings.Contains(chunk, `"`+csrfFormField+`"`) {
		t.Fatalf("JS не использует имя поля %q при отмене скана", csrfFormField)
	}
	if strings.Contains(chunk, "csrf_token") {
		t.Fatalf("в JS осталось неверное имя поля csrf_token (сервер ждёт %q)", csrfFormField)
	}
}
