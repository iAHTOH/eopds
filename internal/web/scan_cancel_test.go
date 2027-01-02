package web

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestScanCancelStopsRunning(t *testing.T) {
	srv, _ := newTestServer(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if !srv.scan.begin(cancel) {
		t.Fatalf("begin: скан уже идёт")
	}

	tok, sess, csrfC := adminSession(t, srv)
	form := url.Values{csrfFormField: {tok}}
	w := doWithCookies(t, srv, http.MethodPost, "/scan/cancel", form, nil, sess, csrfC)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("ожидался редирект 303, получено %d: %s", w.Code, w.Body.String())
	}
	loc, err := w.Result().Location()
	if err != nil {
		t.Fatal(err)
	}
	if loc.Path != "/settings" || loc.Query().Get("sec") != "scan" || loc.Fragment != "" {
		t.Errorf("после отмены ожидался раздел сканирования без якоря, получено %q", loc)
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

func TestCancelledScanPersistsSummary(t *testing.T) {
	srv, st := newTestServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	if !srv.scan.begin(cancel) {
		t.Fatal("scan is already running")
	}
	srv.scan.cancelScan()
	srv.runScanBg(ctx, cancel, []string{t.TempDir()}, 0, false, false, false)
	summary, ok := loadScanSummary(context.Background(), st)
	if !ok || !summary.Cancelled {
		t.Fatalf("missing cancelled scan summary: %+v", summary)
	}
}
