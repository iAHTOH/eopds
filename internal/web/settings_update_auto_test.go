package web

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/platform/config"
)

// Настройка «Автообновление» сохраняется в БД и переживает перезапуск.
func TestAutoUpdateSettingPersist(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()

	if srv.autoUpdateEnabled() {
		t.Fatal("по умолчанию автообновление должно быть выключено")
	}
	if err := srv.saveAutoUpdate(ctx, st, true, 0); err != nil {
		t.Fatalf("save: %v", err)
	}
	if !srv.autoUpdateEnabled() {
		t.Error("после сохранения автообновление должно быть включено")
	}

	// «Перезапуск»: новый сервер читает настройку из БД.
	restarted, err := New(config.Default(), slog.Default())
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	restarted.SetStore(st)
	if err := restarted.LoadUpdateSettings(ctx); err != nil {
		t.Fatalf("load: %v", err)
	}
	if !restarted.autoUpdateEnabled() {
		t.Error("после перезапуска автообновление должно остаться включённым")
	}

	// Выключение тоже переживает перезапуск.
	if err := srv.saveAutoUpdate(ctx, st, false, 0); err != nil {
		t.Fatalf("save off: %v", err)
	}
	restarted2, err := New(config.Default(), slog.Default())
	if err != nil {
		t.Fatalf("new server 2: %v", err)
	}
	restarted2.SetStore(st)
	if err := restarted2.LoadUpdateSettings(ctx); err != nil {
		t.Fatalf("load 2: %v", err)
	}
	if restarted2.autoUpdateEnabled() {
		t.Error("после перезапуска автообновление должно остаться выключенным")
	}
}

// Проваленная версия запоминается, чтобы не повторять её каждую ночь.
func TestAutoUpdateFailedVersionPersist(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()

	srv.markAutoUpdateFailed(ctx, "9.9.9")
	if got := srv.autoUpdateFailedVersion(); got != "9.9.9" {
		t.Fatalf("failed = %q, ожидалось 9.9.9", got)
	}

	restarted, err := New(config.Default(), slog.Default())
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	restarted.SetStore(st)
	if err := restarted.LoadUpdateSettings(ctx); err != nil {
		t.Fatalf("load: %v", err)
	}
	if got := restarted.autoUpdateFailedVersion(); got != "9.9.9" {
		t.Errorf("после перезапуска failed = %q, ожидалось 9.9.9", got)
	}
}

// Окно автоустановки: ночь 03:00–05:00.
func TestInAutoUpdateWindow(t *testing.T) {
	for _, c := range []struct {
		hour int
		want bool
	}{
		{0, false}, {2, false}, {3, true}, {4, true}, {5, false}, {12, false}, {23, false},
	} {
		at := time.Date(2026, 12, 21, c.hour, 30, 0, 0, time.Local)
		if got := inAutoUpdateWindow(at); got != c.want {
			t.Errorf("в %02d:30 окно = %v, ожидалось %v", c.hour, got, c.want)
		}
	}
}

// Решение о применении: все условия собраны в autoUpdateWanted.
func TestAutoUpdateWanted(t *testing.T) {
	night := time.Date(2026, 12, 21, 3, 30, 0, 0, time.Local)
	day := time.Date(2026, 12, 21, 12, 0, 0, 0, time.Local)
	cases := []struct {
		name           string
		on, hasPath    bool
		now            time.Time
		latest, failed string
		want           bool
	}{
		{"ночью всё готово", true, true, night, "0.2.0", "", true},
		{"выключено", false, true, night, "0.2.0", "", false},
		{"нечем обновлять", true, false, night, "0.2.0", "", false},
		{"днём", true, true, day, "0.2.0", "", false},
		{"нет новой версии", true, true, night, "", "", false},
		{"эта версия уже падала", true, true, night, "0.2.0", "0.2.0", false},
		{"падала другая версия", true, true, night, "0.2.0", "0.1.9", true},
	}
	for _, c := range cases {
		if got := autoUpdateWanted(c.on, c.hasPath, c.now, c.latest, c.failed); got != c.want {
			t.Errorf("%s: получено %v, ожидалось %v", c.name, got, c.want)
		}
	}
}

// Шаг автообновления без апдейтера (проверки обновлений выключены) и вне
// окна должен молча выходить: обновление не запускается.
func TestAutoUpdateStepQuietExit(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	if err := srv.saveAutoUpdate(ctx, st, true, 0); err != nil {
		t.Fatalf("save: %v", err)
	}
	// В тестовом конфиге проверка обновлений выключена: апдейтера нет.
	if srv.getUpdater() != nil {
		t.Fatal("в тестовом конфиге апдейтер не должен создаваться")
	}
	srv.autoUpdateStep(ctx, time.Date(2026, 12, 21, 3, 30, 0, 0, time.Local))
	if srv.autoUpdateFailedVersion() != "" {
		t.Errorf("проваленная версия не должна появляться: %q", srv.autoUpdateFailedVersion())
	}
	if !srv.otaMu.TryLock() {
		t.Fatal("OTA не должна была запускаться")
	}
	srv.otaMu.Unlock()
}

// Переключатель «Автообновление» в разделе «Обновления».
func TestAutoUpdateToggleHandler(t *testing.T) {
	srv, _ := newTestServer(t)
	tok, sess, csrfC := adminSession(t, srv)

	on := url.Values{csrfFormField: {tok}, "auto": {"1"}}
	w := doWithCookies(t, srv, http.MethodPost, "/settings/update/auto", on, nil, sess, csrfC)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("включение: ожидался 303, получено %d", w.Code)
	}
	loc := w.Header().Get("Location")
	if !strings.Contains(loc, "sec=updates") || !strings.Contains(loc, "upd=auto_on") {
		t.Fatalf("Location = %q, ожидались sec=updates и upd=auto_on", loc)
	}
	if strings.Contains(loc, "#") {
		t.Fatalf("Location = %q не должен содержать якорь: страница прыгнет вниз", loc)
	}
	if !srv.autoUpdateEnabled() {
		t.Error("после запроса автообновление должно быть включено")
	}

	off := url.Values{csrfFormField: {tok}, "auto": {"0"}}
	w = doWithCookies(t, srv, http.MethodPost, "/settings/update/auto", off, nil, sess, csrfC)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("выключение: ожидался 303, получено %d", w.Code)
	}
	loc = w.Header().Get("Location")
	if !strings.Contains(loc, "upd=auto_off") {
		t.Fatalf("Location = %q, ожидался upd=auto_off", loc)
	}
	if strings.Contains(loc, "#") {
		t.Fatalf("Location = %q не должен содержать якорь: страница прыгнет вниз", loc)
	}
	if srv.autoUpdateEnabled() {
		t.Error("после запроса автообновление должно быть выключено")
	}
}

// В шаблоне страницы «Обновления» есть блок автообновления.
func TestUpdatesAutoSectionTemplate(t *testing.T) {
	h, err := templatesFS.ReadFile("templates/settings.html")
	if err != nil {
		t.Fatalf("read template: %v", err)
	}
	html := string(h)
	for _, want := range []string{
		`id="auto-update"`,
		`action="/settings/update/auto"`,
		`name="auto"`,
		`{{T "upd.auto_warn"}}`,
		`{{T "upd.auto_title"}}`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("в шаблоне нет %q", want)
		}
	}
}
