package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/store"
)

func TestForumContext(t *testing.T) {
	srv, _ := newTestServer(t)
	_, admin, _ := adminSession(t, srv)
	srv.logEvent(t.Context(), store.EventError, "scan.error", map[string]string{"path": "private.fb2", "error": "private@example.org"})
	for page, ids := range map[string][]string{
		"/settings/profile": {"24"}, "/settings?sec=scan": {"15"}, "/settings?sec=log": {"19"},
		"/settings?sec=telegram": {"26", "29"}, "/settings?sec=whatsapp": {"27", "29"},
		"/settings?sec=mail": {"28"}, "/settings?sec=updates": {"18"}, "/settings?sec=backup": {"17"},
	} {
		body := doWithCookies(t, srv, http.MethodGet, page, nil, nil, admin).Body.String()
		for _, id := range ids {
			if !strings.Contains(body, `href="https://eopds.ru/topic/`+id+`"`) {
				t.Errorf("%s: нет инструкции %s", page, id)
			}
		}
		if page == "/settings?sec=log" {
			_, tail, ok := strings.Cut(body, `<textarea id="support-draft"`)
			draft, _, closed := strings.Cut(tail, "</textarea>")
			if !ok || !closed || !strings.Contains(draft, "scan.error") || strings.Contains(draft, "private") {
				t.Error("ожидался черновик с категорией ошибки без персональных данных")
			}
		}
	}
}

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
