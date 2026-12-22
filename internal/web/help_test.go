package web

import (
	"net/http"
	"strings"
	"testing"
)

// Руководство: список глав, глава, обложка, картинка и редирект /doc.
func TestHelpGuide(t *testing.T) {
	srv, _ := newTestServer(t)

	w := do(t, srv, http.MethodGet, "/help", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("/help: статус %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{
		"EOPDS Guide", "/help/guide/speech", "/help/cover/guide/speech.svg",
		"/help/cover/book.svg", "/static/css/help.css",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/help: нет %q", want)
		}
	}

	w = do(t, srv, http.MethodGet, "/help/guide/speech", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("/help/guide/speech: статус %d", w.Code)
	}
	chapter := w.Body.String()
	if !strings.Contains(chapter, "Озвучка и голоса") {
		t.Error("глава: нет заголовка H1")
	}
	if !strings.Contains(chapter, `id="`) {
		t.Error("глава: у разделов нет id")
	}
	if !strings.Contains(chapter, `/help/`) {
		t.Error("глава: ссылки не переписаны на /help")
	}
	if strings.Contains(chapter, `href="speech.md`) || strings.Contains(chapter, `href="../`) {
		t.Error("глава: осталась относительная ссылка на файл")
	}
	if !strings.Contains(chapter, "help-pager") {
		t.Error("глава: нет перехода к соседним главам")
	}

	// Неизвестная глава — 404 и ссылка обратно к руководству.
	w = do(t, srv, http.MethodGet, "/help/net/takoy/glavy", nil, nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("несуществующая глава: статус %d, ожидался 404", w.Code)
	}
	if !strings.Contains(w.Body.String(), "/help") {
		t.Error("404: нет ссылки на руководство")
	}

	// Обложка рисуется в SVG.
	w = do(t, srv, http.MethodGet, "/help/cover/guide/speech.svg", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("обложка: статус %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "image/svg+xml") {
		t.Errorf("обложка: Content-Type %q", ct)
	}
	if !strings.Contains(w.Body.String(), "<svg") {
		t.Error("обложка: не SVG")
	}

	// Картинки из docs/img отдаются.
	w = do(t, srv, http.MethodGet, "/help/img/book-mobile.webp", nil, nil)
	if w.Code != http.StatusOK || w.Body.Len() == 0 {
		t.Errorf("картинка: статус %d, %d байт", w.Code, w.Body.Len())
	}

	// Старый адрес ведёт на /help.
	w = do(t, srv, http.MethodGet, "/doc", nil, nil)
	if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/help" {
		t.Errorf("/doc: статус %d, Location %q", w.Code, w.Header().Get("Location"))
	}
}

// Руководство доступно без входа и не зависит от состояния библиотеки.
func TestHelpPublicWithoutStore(t *testing.T) {
	srv, _ := newTestServer(t)
	w := do(t, srv, http.MethodGet, "/help/guide/library", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("/help/guide/library без входа: статус %d", w.Code)
	}
}

// Пункт «Руководство» есть в подменю «Каталоги» и в списке каталогов.
func TestHelpMenuEntry(t *testing.T) {
	srv, _ := newTestServer(t)
	w := do(t, srv, http.MethodGet, "/help", nil, nil)
	if !strings.Contains(w.Body.String(), `class="catnav-help" href="/help"`) {
		t.Error("в подменю «Каталоги» нет пункта руководства")
	}
	w = do(t, srv, http.MethodGet, "/library", nil, nil)
	if !strings.Contains(w.Body.String(), `href="/help"`) {
		t.Error("в списке каталогов нет строки руководства")
	}
}
