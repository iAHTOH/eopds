package web

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

func TestLogLevelIsSelect(t *testing.T) {
	srv, _ := newTestServer(t)
	_, sess, _ := adminSession(t, srv)
	w := doWithCookies(t, srv, http.MethodGet, "/settings?sec=log&lang=ru", nil, nil, sess)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /settings?sec=log: %d", w.Code)
	}
	body := w.Body.String()
	if strings.Contains(body, `type="radio" name="level"`) {
		t.Fatal("уровень журнала всё ещё показан радиокнопками")
	}
	block := regexp.MustCompile(`(?s)<select[^>]*name="level"[^>]*>(.*?)</select>`).FindStringSubmatch(body)
	if block == nil {
		t.Fatal("нет выпадающего списка уровня журнала")
	}
	options := block[1]
	for _, want := range []string{
		`<option value="error">Только ошибки</option>`,
		`<option value="warn">Предупреждения и ошибки</option>`,
		`<option value="info" selected>Обычный (рекомендуется)</option>`,
		`<option value="debug">Отладка (подробный)</option>`,
	} {
		if !strings.Contains(options, want) {
			t.Errorf("в списке уровня нет %q:\n%s", want, options)
		}
	}

	// Выбранный уровень должен браться из текущего состояния, а не быть жёстко задан.
	srv.applyLogLevel("debug")
	w = doWithCookies(t, srv, http.MethodGet, "/settings?sec=log&lang=ru", nil, nil, sess)
	block = regexp.MustCompile(`(?s)<select[^>]*name="level"[^>]*>(.*?)</select>`).FindStringSubmatch(w.Body.String())
	if block == nil || !strings.Contains(block[1], `<option value="debug" selected>`) ||
		strings.Contains(block[1], `<option value="info" selected>`) {
		t.Fatalf("выпадающий список не отражает текущий уровень debug: %q", block)
	}

	// Журнал HTTP-запросов — стандартный переключатель системы, а не чекбокс.
	switchBlock := regexp.MustCompile(`(?s)<label class="switch">.*?name="http".*?</label>`).FindString(body)
	for _, want := range []string{
		`name="http"`,
		`type="checkbox"`,
		`class="switch-slider"`,
		`class="switch-label"`,
		`Писать каждый HTTP-запрос`,
	} {
		if !strings.Contains(switchBlock, want) {
			t.Errorf("в переключателе HTTP-запросов нет %q: %q", want, switchBlock)
		}
	}

	// Подсказки вынесены в знак вопроса, а кнопка — стандартная «Сохранить».
	for _, want := range []string{
		`data-tip="Чем ниже уровень, тем меньше подробностей и меньше журнал. Debug — для диагностики: пишет каждую разобранную книгу и тайминги запросов. Для диагностики сканирования включите «Отладка» и запустите скан: в журнале появится строка с разбивкой времени (zip_open, zip_parse, file_parse, emit)."`,
		`data-tip="По умолчанию выключено: на активной библиотеке это тысячи строк в час. Ошибки сервера и медленные запросы (дольше 2 с) пишутся всегда."`,
		`<button type="submit" class="btn btn-accent">Сохранить</button>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("на странице журнала нет %q", want)
		}
	}
	if strings.Contains(body, `class="alert alert-info" role="note"`) {
		t.Error("плашка с текстом про диагностику сканирования должна быть убрана со страницы")
	}
	if strings.Contains(body, `class="btn btn-primary"`) || strings.Contains(body, `>Применить<`) {
		t.Error("кнопка сохранения должна быть стандартной, а не растянутой на всю ширину")
	}
}
