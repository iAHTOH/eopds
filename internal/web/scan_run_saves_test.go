package web

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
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

func TestDashboardReportsEmptyBookFiles(t *testing.T) {
	srv, st := newTestServer(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "empty.fb2"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	const validFB2 = `<FictionBook><description><title-info><book-title>Valid</book-title></title-info></description></FictionBook>`
	if err := os.WriteFile(filepath.Join(root, "valid.fb2"), []byte(validFB2), 0o600); err != nil {
		t.Fatal(err)
	}
	writeLibraryTestArchive(t, filepath.Join(root, "books.zip"), "nested/empty.fb2", "")

	run := func() ScanSummary {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		if !srv.scan.begin(cancel) {
			t.Fatal("scan is already running")
		}
		srv.runScanBg(ctx, cancel, []string{root}, 0, false, false, false)
		summary, ok := loadScanSummary(context.Background(), st)
		if !ok || summary.ImportErrors != 0 {
			t.Fatalf("expected scan without errors, got %+v", summary)
		}
		return summary
	}
	if summary := run(); summary.Found != 1 || summary.Created != 1 {
		t.Fatalf("expected only the valid book to be imported, got %+v", summary)
	}
	if summary := run(); summary.Skipped != 3 || summary.Found != 0 {
		t.Fatalf("expected unchanged sources to be skipped, got %+v", summary)
	}

	_, sess, csrfC := adminSession(t, srv)
	w := doWithCookies(t, srv, http.MethodGet, "/dashboard?lang=ru", nil, nil, sess, csrfC)
	if w.Code != http.StatusOK {
		t.Fatalf("dashboard returned HTTP %d", w.Code)
	}
	html := w.Body.String()
	const reason = "пропущен, потому что он пуст (0 байт)."
	for _, path := range []string{filepath.Base(root) + "/empty.fb2", "books.zip/nested/empty.fb2"} {
		if !strings.Contains(html, path+"» "+reason) {
			t.Errorf("dashboard is missing the warning for %q", path)
		}
	}
	if got := strings.Count(html, reason); got != 2 {
		t.Errorf("dashboard shows %d empty file warnings, want 2", got)
	}
}
