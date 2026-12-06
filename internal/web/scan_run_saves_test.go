package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// TestScanRunSavesInputs — «Запустить сканирование» сохраняет каталоги и
// переключатель INPX (отдельной кнопки сохранения больше нет).
func TestScanRunSavesInputs(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()

	tok, sess, csrfC := adminSession(t, srv)
	form := url.Values{}
	form.Set(csrfFormField, tok)
	form.Add("path", "/books")
	form.Add("use_inpx", "1")

	doWithCookies(t, srv, http.MethodPost, "/scan/run", form, nil, sess, csrfC)

	paths, err := loadScanPaths(ctx, st)
	if err != nil {
		t.Fatalf("loadScanPaths: %v", err)
	}
	if len(paths) != 1 || paths[0] != "/books" {
		t.Fatalf("каталоги = %v, want [/books]", paths)
	}
	if !loadScanUseINPX(ctx, st) {
		t.Fatalf("флаг use_inpx не сохранён при запуске скана")
	}
}

// TestScanRunUncheckedDisablesINPX — снятый чекбокс выключает настройку.
func TestScanRunUncheckedDisablesINPX(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	_ = st.SetSetting(ctx, scanUseINPXKey, "1", 0)
	_ = st.SetSetting(ctx, scanPathsKey, `["/old"]`, 0)

	tok, sess, csrfC := adminSession(t, srv)
	form := url.Values{}
	form.Set(csrfFormField, tok)
	form.Add("path", "/books")
	form.Add("use_inpx", "0")

	doWithCookies(t, srv, http.MethodPost, "/scan/run", form, nil, sess, csrfC)

	if loadScanUseINPX(ctx, st) {
		t.Fatalf("флаг use_inpx остался включённым после снятия чекбокса")
	}
	paths, _ := loadScanPaths(ctx, st)
	if len(paths) != 1 || paths[0] != "/books" {
		t.Fatalf("каталоги = %v, want [/books]", paths)
	}
}

// TestScanRunKeepsINPXWhenFieldAbsent — если поле не пришло (прямой POST),
// настройка не сбрасывается.
func TestScanRunKeepsINPXWhenFieldAbsent(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	_ = st.SetSetting(ctx, scanUseINPXKey, "1", 0)

	tok, sess, csrfC := adminSession(t, srv)
	form := url.Values{}
	form.Set(csrfFormField, tok) // без use_inpx и без path

	doWithCookies(t, srv, http.MethodPost, "/scan/run", form, nil, sess, csrfC)

	if !loadScanUseINPX(ctx, st) {
		t.Fatalf("флаг use_inpx сброшен POST-ом без поля use_inpx")
	}
}

// TestScanSectionHasNoSaveButton — на странице сканирования нет кнопки
// «Сохранить»: настройки применяются запуском.
func TestScanSectionHasNoSaveButton(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	_ = st.SetSetting(ctx, scanPathsKey, `["/books"]`, 0)

	_, sess, csrfC := adminSession(t, srv)
	w := doWithCookies(t, srv, http.MethodGet, "/settings?sec=scan", nil, nil, sess, csrfC)
	html := w.Body.String()

	// Находим форму каталогов и убеждаемся, что в ней нет submit-кнопки.
	i := strings.Index(html, `class="scan-dirs"`)
	if i < 0 {
		t.Fatalf("нет формы каталогов")
	}
	j := strings.Index(html[i:], "</form>")
	if j < 0 {
		t.Fatalf("форма каталогов не закрыта")
	}
	dirsFormHTML := html[i : i+j]
	if strings.Contains(dirsFormHTML, `type="submit"`) {
		t.Fatalf("в форме каталогов осталась кнопка submit:\n%s", dirsFormHTML)
	}
	// Переключатель по-прежнему на месте.
	if !strings.Contains(dirsFormHTML, `name="use_inpx"`) {
		t.Fatalf("пропал переключатель use_inpx")
	}
}
