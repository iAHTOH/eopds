package web

import (
	"net/http"
	"strings"
	"testing"
)

// TestUpdatesPageLayout проверяет разметку панели «Что нового» на странице
// «Настройки → Обновления»: это обычная кнопка-переключатель (не <summary>,
// из-за которого курсор вёл себя как поле ввода), кнопка связана с панелью
// через aria-controls/aria-expanded, а панель — блоки версий .upd-notes-item.
func TestUpdatesPageLayout(t *testing.T) {
	h, err := templatesFS.ReadFile("templates/settings.html")
	if err != nil {
		t.Fatalf("read template: %v", err)
	}
	html := string(h)
	for _, want := range []string{
		`<button type="button" class="btn" id="upd-notes-toggle"`,
		`aria-controls="upd-notes" aria-expanded="false"`,
		`<div class="upd-notes" id="upd-notes">`,
		`class="upd-notes-item"`,
		`class="upd-notes-body"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("в шаблоне нет %q", want)
		}
	}
	if strings.Contains(html, "<details class=\"upd-notes\">") || strings.Contains(html, "<summary>") {
		t.Fatal("панель не должна быть <details>/<summary>: нужна обычная кнопка")
	}

	// Страница «Обновления» открывается у администратора (код 200).
	srv, _ := newTestServer(t)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	if w := do(t, srv, http.MethodGet, "/settings?sec=updates", nil, hdr); w.Code != http.StatusOK {
		t.Fatalf("GET /settings?sec=updates: %d", w.Code)
	}
}
