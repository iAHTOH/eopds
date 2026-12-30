package web

import (
	"net/http"
	"strings"
	"testing"
)

func TestBaseURLHintIsQuestionTooltip(t *testing.T) {
	srv, _ := newTestServer(t)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	w := do(t, srv, http.MethodGet, "/settings?sec=general&lang=ru", nil, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /settings?sec=general: %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, `data-tip="Публичный адрес для OPDS, ссылок в письмах и ботах. Укажите адрес, по которому читатели открывают библиотеку, например https://library.example.com. Если поле пустое, заголовки запроса для ссылок не используются, а в письма попадают относительные ссылки."`) {
		t.Error("нет подсказки-вопроса у базового URL")
	}
	if strings.Contains(body, `id="base-url-hint"`) {
		t.Error("видимое описание базового URL должно быть скрыто под знаком вопроса")
	}
	if !strings.Contains(body, `id="base-url-input"`) {
		t.Error("нет поля базового URL")
	}
}
