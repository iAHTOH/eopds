package web

import (
	"net/http"
	"strings"
	"testing"
)

// Ссылка на форум поддержки должна быть доступна с главной, в руководстве,
// на странице входа и в футере каталога.
func TestSupportForumLinks(t *testing.T) {
	srv, _ := newTestServer(t)
	const forum = `href="https://eopds.ru/"`
	for _, path := range []string{"/", "/help", "/login", "/library"} {
		w := do(t, srv, http.MethodGet, path, nil, nil)
		if w.Code != http.StatusOK {
			t.Errorf("GET %s: HTTP %d", path, w.Code)
			continue
		}
		body := w.Body.String()
		if !strings.Contains(body, forum) {
			t.Errorf("GET %s: нет ссылки на форум поддержки", path)
		}
		if !strings.Contains(body, `target="_blank"`) || !strings.Contains(body, `rel="noopener"`) {
			t.Errorf("GET %s: внешняя ссылка должна открываться в новой вкладке безопасно", path)
		}
	}
}
