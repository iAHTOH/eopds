package web

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// Ссылки «Подробнее» из настроек: на каждой странице настроек есть ссылка
// на главу руководства, и каждая такая ссылка ведёт в существующую главу
// с существующим якорем.
func TestSettingsHelpLinks(t *testing.T) {
	srv, _ := newTestServer(t)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}

	pages := []string{
		"/settings?sec=users",
		"/settings?sec=scan",
		"/settings?sec=genres",
		"/settings?sec=mail",
		"/settings?sec=telegram",
		"/settings?sec=whatsapp",
		"/settings?sec=speech",
		"/settings?sec=general",
		"/settings?sec=updates",
		"/settings?sec=log",
		"/settings/profile",
	}

	linkRe := regexp.MustCompile(`class="help-more"><a href="(/help/[^"#]+)#([^"]+)"`)
	seen := make(map[string]bool)

	for _, url := range pages {
		w := do(t, srv, http.MethodGet, url, nil, hdr)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: статус %d", url, w.Code)
		}
		body := w.Body.String()
		if !strings.Contains(body, `class="help-more"`) {
			t.Errorf("%s: нет ссылки «Подробнее в руководстве»", url)
			continue
		}
		m := linkRe.FindStringSubmatch(body)
		if m == nil {
			t.Errorf("%s: ссылка «Подробнее» без якоря /help/<глава>#<id>", url)
			continue
		}
		seen[m[1]+"#"+m[2]] = true
	}

	if len(seen) < 10 {
		t.Errorf("ссылок «Подробнее» мало: %d", len(seen))
	}

	// Каждая ссылка открывает существующую главу с нужным якорем.
	for target := range seen {
		parts := strings.SplitN(target, "#", 2)
		w := do(t, srv, http.MethodGet, parts[0], nil, nil)
		if w.Code != http.StatusOK {
			t.Errorf("%s: статус %d", parts[0], w.Code)
			continue
		}
		if !strings.Contains(w.Body.String(), `id="`+parts[1]+`"`) {
			t.Errorf("%s: в главе нет якоря %s", parts[0], parts[1])
		}
	}
}

// Явный якорь не должен попадать в аннотацию главы: карточка руководства
// показывает первый абзац, а не пустой <p> с якорем.
func TestHelpAnchorKeepsSummary(t *testing.T) {
	srv, _ := newTestServer(t)
	w := do(t, srv, http.MethodGet, "/help", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("/help: статус %d", w.Code)
	}
	// Аннотация главы «Сканирование библиотеки» начинается с текста, а не с тега.
	if !strings.Contains(w.Body.String(), "наполняет каталог библиотеки") {
		t.Error("/help: пропала аннотация главы про сканирование")
	}
}
