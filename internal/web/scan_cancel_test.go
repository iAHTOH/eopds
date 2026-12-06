package web

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"
)

// TestScanCancelStopsRunning — POST /scan/cancel прерывает идущий скан:
// контекст scansvc отменяется, состояние помечается «cancelled».
func TestScanCancelStopsRunning(t *testing.T) {
	srv, _ := newTestServer(t)

	if !srv.scan.begin() {
		t.Fatalf("begin: скан уже идёт")
	}
	ctx, cancel := context.WithCancel(context.Background())
	srv.scan.trackCancel(cancel)

	tok, sess, csrfC := adminSession(t, srv)
	form := url.Values{csrfFormField: {tok}}
	w := doWithCookies(t, srv, http.MethodPost, "/scan/cancel", form, nil, sess, csrfC)
	if w.Code != http.StatusSeeOther && w.Code != http.StatusOK {
		t.Fatalf("ожидался редирект/200, получено %d: %s", w.Code, w.Body.String())
	}

	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatalf("контекст скана не отменён после /scan/cancel")
	}
	if !srv.scan.wasCancelled() {
		t.Fatalf("состояние скана не помечено как отменённое")
	}

	srv.scan.finish(nil)
	snap := srv.scan.snapshot()
	if snap.Running {
		t.Fatalf("скан не завершён")
	}
	if !snap.Cancelled {
		t.Fatalf("снимок не сообщает об отмене")
	}
}

// TestScanCancelWhenIdle — отмена без скана безопасна (stopped=false).
func TestScanCancelWhenIdle(t *testing.T) {
	srv, _ := newTestServer(t)
	tok, sess, csrfC := adminSession(t, srv)
	form := url.Values{csrfFormField: {tok}}
	w := doWithCookies(t, srv, http.MethodPost, "/scan/cancel", form,
		map[string]string{"Accept": "application/json"}, sess, csrfC)
	if w.Code != http.StatusOK {
		t.Fatalf("ожидался 200, получено %d: %s", w.Code, w.Body.String())
	}
	if srv.scan.wasCancelled() {
		t.Fatalf("отмена без активного скана не должна помечать состояние")
	}
}
