package web

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// Глава «Команды eopds» открывается в руководстве, а ссылки из неё на
// разделы других глав ведут на существующие якоря.
func TestHelpCLIChapter(t *testing.T) {
	srv, _ := newTestServer(t)
	w := do(t, srv, http.MethodGet, "/help/admin/cli", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /help/admin/cli: статус %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{
		"eopds serve", "eopds scan", "eopds backup", "demo-seed", "docs-epub",
		"eopds version", "eopds help",
		"--workers", "--if-missing", "--out",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("в главе про команды нет %q", want)
		}
	}

	// Каждая ссылка на раздел другой главы находит этот якорь.
	linkRe := regexp.MustCompile(`href="(/help/[^"#]+)#([^"]+)"`)
	for _, m := range linkRe.FindAllStringSubmatch(body, -1) {
		page := do(t, srv, http.MethodGet, m[1], nil, nil)
		if page.Code != http.StatusOK {
			t.Errorf("%s: статус %d", m[1], page.Code)
			continue
		}
		if !strings.Contains(page.Body.String(), `id="`+m[2]+`"`) {
			t.Errorf("%s: нет якоря %s", m[1], m[2])
		}
	}
}

// Глава о резервном копировании называется коротко.
func TestHelpBackupTitleShort(t *testing.T) {
	srv, _ := newTestServer(t)
	w := do(t, srv, http.MethodGet, "/help", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /help: статус %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "admin/cli") {
		t.Error("в оглавлении руководства нет главы про команды")
	}
	if strings.Contains(body, "Резервное копирование пользовательских данных") {
		t.Error("старый длинный заголовок главы о копиях остался")
	}
}
