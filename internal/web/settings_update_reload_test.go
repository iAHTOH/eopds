package web

import (
	"net/http"
	"strings"
	"testing"
)

// TestUpdatesPageWithCacheBustKeepsCSS — регрессия к багу «страница без CSS
// после OTA».
//
// После применения обновления скрипт блока #upd-restart делает полную
// перезагрузку через location.replace с ?v=<время> (обход кеша браузера).
// Страница по такому адресу обязана отдаваться с теми же <link
// rel="stylesheet">, что и обычная: ссылки в layout абсолютные
// (/static/css/...), а параметр запроса на них влиять не должен.
//
// Тест ловит и «порчу» разметки в таком ответе (например, если редирект на
// ?v= попадёт в ветку, отдающую неполную страницу или ошибку).
func TestUpdatesPageWithCacheBustKeepsCSS(t *testing.T) {
	srv, _ := newTestServer(t)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}

	// Адрес в точности повторяет перезагрузку после OTA:
	// sec=updates, lang, v=<метка времени>, якорь #version.
	for _, target := range []string{
		"/settings?sec=updates&lang=ru&v=1700000000000",
		"/settings?sec=updates&lang=ru&v=1700000000000&upd=applied",
	} {
		w := do(t, srv, http.MethodGet, target, nil, hdr)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: код %d, ожидался 200", target, w.Code)
		}
		html := w.Body.String()
		// Абсолютные ссылки: с ними ?v= в адресе страницы не ломает
		// подгрузку стилей из /static/.
		for _, want := range []string{
			`<link rel="stylesheet" href="/static/css/base.css">`,
			`<link rel="stylesheet" href="/static/css/library.css">`,
			`<link rel="stylesheet" href="/static/css/messages.css">`,
		} {
			if !strings.Contains(html, want) {
				t.Fatalf("GET %s: в ответе нет %s", target, want)
			}
		}
		// Относительных ссылок на CSS в разметке быть не должно: именно они
		// при неудачном базовом адресе дают «страницу без стилей».
		if strings.Contains(html, `href="css/`) || strings.Contains(html, `href="/css/`) {
			t.Fatalf("GET %s: ссылка на CSS без /static/ префикса", target)
		}
		if strings.Contains(html, "<base ") {
			t.Fatalf("GET %s: неожиданный <base> в разметке", target)
		}
		// Тело страницы действительно отрисовано, а не ошибка/заглушка:
		// активный пункт навигации «Обновления» и общая шапка на месте.
		if !strings.Contains(html, `class="settings-nav-item active">`) ||
			!strings.Contains(html, "/settings?sec=updates") {
			t.Fatalf("GET %s: страница настроек не отрисована", target)
		}
		if !strings.Contains(html, `class="topbar"`) {
			t.Fatalf("GET %s: в ответе нет шапки — страница отдана не целиком", target)
		}
	}
}

// TestStaticCSSReachable проверяет, что ресурсы, на которые ссылается
// страница, реально отдаются сервером (HTTP 200 и непустое тело). Без этого
// ссылка в разметке может быть правильной, а стилей у пользователя — нет.
func TestStaticCSSReachable(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, p := range []string{
		"/static/css/base.css",
		"/static/css/library.css",
		"/static/css/messages.css",
		"/static/css/base.css?v=1700000000000",
	} {
		w := do(t, srv, http.MethodGet, p, nil, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: код %d, ожидался 200", p, w.Code)
		}
		if w.Body.Len() == 0 {
			t.Fatalf("GET %s: пустое тело", p)
		}
	}
}
