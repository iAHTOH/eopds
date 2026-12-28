package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/iAHTOH/eopds/internal/store"
)

// cacheSizeCounterStore считает обращения к CacheSize, чтобы страница
// настроек не вызывала дорогой подсчёт синхронно.
type cacheSizeCounterStore struct {
	store.Store
	calls int32
	size  store.CacheSize
}

func (s *cacheSizeCounterStore) CacheSize() store.CacheSize {
	atomic.AddInt32(&s.calls, 1)
	return s.size
}

func TestScanSettingsLoadsCacheSizeAsynchronously(t *testing.T) {
	srv, st := newTestServer(t)
	wrapped := &cacheSizeCounterStore{
		Store: st,
		size: store.CacheSize{
			Known:       true,
			Bytes:       2048,
			Files:       3,
			Covers:      4,
			Annotations: 5,
		},
	}
	srv.SetStore(wrapped)
	_, sess, _ := adminSession(t, srv)

	// Страница «Настройки → Сканирование» не должна блокироваться на подсчёте
	// размера кеша: размер запрашивается отдельным запросом после загрузки.
	w := doWithCookies(t, srv, http.MethodGet, "/settings?sec=scan&lang=ru", nil, nil, sess)
	if w.Code != http.StatusOK {
		t.Fatalf("GET settings scan: %d", w.Code)
	}
	if got := atomic.LoadInt32(&wrapped.calls); got != 0 {
		t.Fatalf("страница настроек вызвала CacheSize %d раз синхронно, ожидалось 0", got)
	}
	if !strings.Contains(w.Body.String(), `id="cache-size"`) {
		t.Fatal("на странице нет блока cache-size для отложенной загрузки")
	}

	w = doWithCookies(t, srv, http.MethodGet, "/settings/cache-size?lang=ru", nil,
		map[string]string{"Accept": "application/json"}, sess)
	if w.Code != http.StatusOK {
		t.Fatalf("GET cache-size: %d", w.Code)
	}
	var resp struct {
		Known bool   `json:"known"`
		Text  string `json:"text"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode cache-size: %v", err)
	}
	if !resp.Known {
		t.Error("ожидалось known=true")
	}
	for _, want := range []string{"2 КБ", "файлов обложек — 3", "записей аннотаций — 5"} {
		if !strings.Contains(resp.Text, want) {
			t.Errorf("text = %q, нет %q", resp.Text, want)
		}
	}
	if got := atomic.LoadInt32(&wrapped.calls); got != 1 {
		t.Fatalf("отдельный запрос вызвал CacheSize %d раз, ожидалось 1", got)
	}
}
