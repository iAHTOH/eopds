package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/store"
)

// TestClearLibraryRunsInBackground — POST /settings/clear-library отвечает
// редиректом сразу, не дожидаясь очистки, а статус отдаётся через
// /settings/clear-status. Раньше запрос висел минутами без обратной связи.
func TestClearLibraryRunsInBackground(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()

	// Немного данных, чтобы очистке было что удалять.
	if _, err := st.ImportBooks(ctx, []store.IngestBook{
		{RelPath: "a", Filename: "a.fb2", Title: "A", Format: "fb2"},
		{RelPath: "a", Filename: "b.fb2", Title: "B", Format: "fb2"},
	}); err != nil {
		t.Fatalf("import: %v", err)
	}

	tok, sess, csrfC := adminSession(t, srv)
	form := url.Values{csrfFormField: {tok}, "confirm": {"yes"}}
	w := doWithCookies(t, srv, http.MethodPost, "/settings/clear-library", form, nil, sess, csrfC)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("ожидался редирект 303, получено %d", w.Code)
	}

	// Ждём завершения фоновой очистки (в тесте это доли секунды).
	deadline := time.Now().Add(5 * time.Second)
	var snap ClearStateSnapshot
	for time.Now().Before(deadline) {
		w := doWithCookies(t, srv, http.MethodGet, "/settings/clear-status", nil,
			map[string]string{"Accept": "application/json"}, sess, csrfC)
		if w.Code != http.StatusOK {
			t.Fatalf("clear-status: %d", w.Code)
		}
		if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
			t.Fatalf("json: %v", err)
		}
		if !snap.Running {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if snap.Running {
		t.Fatalf("очистка не завершилась за отведённое время")
	}
	if snap.LastError != "" {
		t.Fatalf("ошибка очистки: %s", snap.LastError)
	}
	if !snap.Done {
		t.Fatalf("снимок не сообщает об успешном завершении")
	}
	if snap.Books != 2 {
		t.Fatalf("удалено книг = %d, want 2", snap.Books)
	}

	// Библиотека действительно пуста.
	stt, err := st.Stats(ctx)
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if stt.Books != 0 {
		t.Fatalf("после очистки книг осталось: %d", stt.Books)
	}
}

// TestClearStatusIdle — при отсутствии очистки статус спокойный (running=false).
func TestClearStatusIdle(t *testing.T) {
	srv, _ := newTestServer(t)
	_, sess, csrfC := adminSession(t, srv)
	w := doWithCookies(t, srv, http.MethodGet, "/settings/clear-status", nil,
		map[string]string{"Accept": "application/json"}, sess, csrfC)
	if w.Code != http.StatusOK {
		t.Fatalf("clear-status: %d", w.Code)
	}
	var snap ClearStateSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatalf("json: %v", err)
	}
	if snap.Running {
		t.Fatalf("очистка не должна идти")
	}
}

// TestClearPageHasProgressBox — на странице есть плашка прогресса очистки
// и связка с эндпоинтом статуса.
func TestClearPageHasProgressBox(t *testing.T) {
	srv, _ := newTestServer(t)
	_, sess, csrfC := adminSession(t, srv)
	w := doWithCookies(t, srv, http.MethodGet, "/settings?sec=scan", nil, nil, sess, csrfC)
	html := w.Body.String()
	for _, need := range []string{"clear-progress", "/settings/clear-status", "cl-stage"} {
		if !strings.Contains(html, need) {
			t.Fatalf("на странице нет %q", need)
		}
	}
}
