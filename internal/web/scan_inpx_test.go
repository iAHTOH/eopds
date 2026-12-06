package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/store"
)

// TestSaveScanPathsStoresINPXFlag — переключатель «использовать INPX»
// сохраняется вместе с каталогами и читается обратно.
func TestSaveScanPathsStoresINPXFlag(t *testing.T) {
	srv, st := newTestServer(t)
	form := url.Values{}
	form.Set("path", "/books")
	form.Set("use_inpx", "1")

	tok, sess, csrfC := adminSession(t, srv)
	form.Set(csrfFormField, tok)
	w := doWithCookies(t, srv, http.MethodPost, "/settings/scan-dirs", form, nil, sess, csrfC)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("ожидался редирект, получено %d: %s", w.Code, w.Body.String())
	}

	ctx := context.Background()
	got, err := st.GetSetting(ctx, scanUseINPXKey)
	if err != nil {
		t.Fatalf("настройка %s не сохранена: %v", scanUseINPXKey, err)
	}
	if strings.TrimSpace(got) != "1" {
		t.Fatalf("%s = %q, want \"1\"", scanUseINPXKey, got)
	}
	if !loadScanUseINPX(ctx, st) {
		t.Fatalf("loadScanUseINPX вернул false после сохранения \"1\"")
	}
}

// TestSaveScanPathsUncheckedStoresZero — снятый чекбокс пишет "0".
func TestSaveScanPathsUncheckedStoresZero(t *testing.T) {
	srv, st := newTestServer(t)
	if err := st.SetSetting(context.Background(), scanUseINPXKey, "1", 0); err != nil {
		t.Fatal(err)
	}
	form := url.Values{}
	form.Set("path", "/books")

	tok, sess, csrfC := adminSession(t, srv)
	form.Set(csrfFormField, tok)
	w := doWithCookies(t, srv, http.MethodPost, "/settings/scan-dirs", form, nil, sess, csrfC)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("ожидался редирект, получено %d: %s", w.Code, w.Body.String())
	}

	if loadScanUseINPX(context.Background(), st) {
		t.Fatalf("после снятия чекбокса настройка осталась включённой")
	}
}

// TestScanPageShowsCheckedSwitch — settingsData отдаёт в шаблон ScanUseINPX=true,
// то есть переключатель на странице будет отмечен.
func TestScanPageShowsCheckedSwitch(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	_ = st.SetSetting(ctx, scanPathsKey, `["/books"]`, 0)
	_ = st.SetSetting(ctx, scanUseINPXKey, "1", 0)

	data := map[string]any{}
	r := httptest.NewRequest(http.MethodGet, "/settings?sec=scan", nil)
	r = r.WithContext(ctx)
	// Раздел settings выбирается по правам пользователя: без root-админа
	// в контексте он откатывается на «general».
	r = r.WithContext(context.WithValue(ctx, userCtxKey,
		&store.User{ID: 1, Username: "root", Role: "admin", IsRoot: true}))
	srv.settingsData(r, data)
	if v, ok := data["ScanUseINPX"].(bool); !ok || !v {
		t.Fatalf("ScanUseINPX в данных страницы = %#v, want true", data["ScanUseINPX"])
	}
}
