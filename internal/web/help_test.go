package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/platform/i18n"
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

// Глава о резервном копировании есть в руководстве, её якорь ведёт со
// страницы раздела настроек, а текст показывает формат .eopds.
func TestHelpBackupChapter(t *testing.T) {
	srv, _ := newTestServer(t)
	w := do(t, srv, http.MethodGet, "/help", nil, nil)
	if !strings.Contains(w.Body.String(), "/help/admin/backup") {
		t.Error("/help: нет главы о резервном копировании")
	}
	w = do(t, srv, http.MethodGet, "/help/admin/backup", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("/help/admin/backup: статус %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{
		"Резервное копирование пользовательских данных",
		`id="settings-backup"`,
		// Якорь расписания: на него ведёт ссылка из поля расписания.
		`id="schedule"`,
		`id="restore"`,
		".eopds",
		"eopds-backup.json",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/help/admin/backup: нет %q", want)
		}
	}
}

// Шапка руководства помнит вошедшего: у /help то же меню профиля с
// аватаркой, что у остальных страниц (раньше /help отдавался без разбора
// сессии, и в шапке пропадали аватарка и меню, хотя сессия жива).
func TestHelpKeepsUserInHeader(t *testing.T) {
	srv, _ := newTestServer(t)
	_, sess, csrfC := adminSession(t, srv)
	for _, target := range []string{"/help", "/help/admin/backup", "/help?lang=ru"} {
		w := doWithCookies(t, srv, http.MethodGet, target, nil, nil, sess, csrfC)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: статус %d", target, w.Code)
		}
		body := w.Body.String()
		if !strings.Contains(body, `class="usermenu has-sub"`) {
			t.Errorf("%s: в шапке нет меню профиля, пользователь не узнан", target)
		}
		if strings.Contains(body, `class="icon-btn topbar-login"`) {
			t.Errorf("%s: шапка предлагает вход вместо профиля", target)
		}
		// Форма выхода в меню должна быть с CSRF-полем: на /help его нет,
		// если страница отрисована без сессии.
		if !strings.Contains(body, `action="/logout"`) {
			t.Errorf("%s: в шапке нет выхода из профиля", target)
		}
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

// Числа с формами слов: «1 раздел», «2 раздела», «5 разделов».
func TestPluralForms(t *testing.T) {
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatalf("i18n.Load: %v", err)
	}
	ru := plural(bundle.Translator("ru"), "ru")
	en := plural(bundle.Translator("en"), "en")
	cases := []struct {
		fn   func(int, string) string
		n    int
		base string
		want string
	}{
		{ru, 1, "help.sections", "1 раздел"},
		{ru, 2, "help.sections", "2 раздела"},
		{ru, 4, "help.sections", "4 раздела"},
		{ru, 5, "help.sections", "5 разделов"},
		{ru, 11, "help.sections", "11 разделов"},
		{ru, 21, "help.sections", "21 раздел"},
		{ru, 12, "help.chapters", "12 глав"},
		{ru, 32, "help.chapters", "32 главы"},
		{en, 1, "help.sections", "1 section"},
		{en, 2, "help.sections", "2 sections"},
		{en, 1, "help.chapters", "1 chapter"},
	}
	for _, c := range cases {
		if got := c.fn(c.n, c.base); got != c.want {
			t.Errorf("plural(%d, %q) = %q, ожидалось %q", c.n, c.base, got, c.want)
		}
	}
}

// Косметика руководства: <title> страниц и подпись глав без подразделов.
func TestHelpCosmetics(t *testing.T) {
	srv, _ := newTestServer(t)

	w := do(t, srv, http.MethodGet, "/help", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("/help: статус %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "<title>Guide &middot; ") {
		t.Error("/help: в <title> нет названия руководства")
	}
	if !strings.Contains(body, ">no subheadings &middot; ") {
		t.Error("/help: у глав без подразделов нет подписи")
	}
	if strings.Contains(body, ">0 sections") {
		t.Error("/help: ноль разделов выводится числом")
	}

	// Язык интерфейса: на русском — русские формы.
	w = do(t, srv, http.MethodGet, "/help?lang=ru", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("/help?lang=ru: статус %d", w.Code)
	}
	ru := w.Body.String()
	if !strings.Contains(ru, "<title>Руководство &middot; ") {
		t.Error("/help?lang=ru: в <title> нет названия руководства")
	}
	if !strings.Contains(ru, ">без подразделов &middot; ") {
		t.Error("/help?lang=ru: нет подписи для глав без подразделов")
	}

	// Глава: в <title> её название.
	w = do(t, srv, http.MethodGet, "/help/guide/speech", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("/help/guide/speech: статус %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "<title>Озвучка и голоса &middot; ") {
		t.Error("глава: в <title> нет названия главы")
	}
}
