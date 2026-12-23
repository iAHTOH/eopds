package web

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/platform/cron"
)

// Расписание сканирования: сохранение выражения, страница показывает поле,
// подсказку, ссылку на руководство и ближайший запуск.
func TestScanScheduleSave(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	tok, sess, csrfC := adminSession(t, srv)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}

	post := func(spec string) string {
		form := url.Values{}
		form.Set(csrfFormField, tok)
		form.Set("schedule", spec)
		w := doWithCookies(t, srv, http.MethodPost, "/settings/scan/schedule", form, nil, sess, csrfC)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("POST /settings/scan/schedule: %d", w.Code)
		}
		return w.Header().Get("Location")
	}

	// Лишние пробелы убраны, выражение сохранено.
	loc := post("  0   4 *  *  * ")
	if !strings.Contains(loc, "scan_ok=1") {
		t.Errorf("редирект %q, ожидалась плашка об успехе", loc)
	}
	if got := loadScanSchedule(ctx, st); got != "0 4 * * *" {
		t.Errorf("расписание = %q, ожидалось %q", got, "0 4 * * *")
	}

	// Страница: поле, подсказка, ссылка на руководство, следующий запуск.
	page := do(t, srv, http.MethodGet, "/settings?sec=scan", nil, hdr)
	body := page.Body.String()
	for _, want := range []string{
		`action="/settings/scan/schedule"`,
		`name="schedule"`,
		`placeholder="0 4 * * *"`,
		"/help/admin/scanner#schedule",
		"Next run:",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("на странице сканирования нет %q", want)
		}
	}

	// Неверное выражение не сохраняется: прежнее на месте, в редиректе —
	// поле с ошибкой, страница показывает пояснение этого поля.
	for _, bad := range []struct{ spec, field string }{
		{"0 4 * *", "count"},
		{"0 24 * * *", "hour"},
		{"*/0 * * * *", "minute"},
		{"0 0 30 2 *", "dom"},
	} {
		loc = post(bad.spec)
		if !strings.Contains(loc, "scan_err=schedule_bad") || !strings.Contains(loc, "scan_field="+bad.field) {
			t.Errorf("%q: редирект %q, ожидалась плашка с полем %s", bad.spec, loc, bad.field)
		}
		if got := loadScanSchedule(ctx, st); got != "0 4 * * *" {
			t.Errorf("%q: расписание перезаписано на %q", bad.spec, got)
		}
	}
	page = do(t, srv, http.MethodGet, "/settings?sec=scan&scan_err=schedule_bad&scan_field=hour", nil, hdr)
	if !strings.Contains(page.Body.String(), "Bad hour field") {
		t.Error("плашка не поясняет, что ошибка в поле «час»")
	}

	// Пустое поле — расписание выключено.
	post("")
	if got := loadScanSchedule(ctx, st); got != "" {
		t.Errorf("расписание не выключено пустым полем: %q", got)
	}
	page = do(t, srv, http.MethodGet, "/settings?sec=scan", nil, hdr)
	if !strings.Contains(page.Body.String(), "Schedule is off.") {
		t.Error("страница не показала, что расписание выключено")
	}
}

// scanDue: расписание сканирования по выражению cron.
func TestScanDue(t *testing.T) {
	parsed := func(spec string) *cron.Schedule {
		sc, err := cron.Parse(spec)
		if err != nil {
			t.Fatalf("разбор %q: %v", spec, err)
		}
		return &sc
	}
	day := time.Date(2027, 3, 10, 4, 0, 0, 0, time.Local)
	if scanDue(day.Add(-time.Minute), parsed("0 4 * * *"), day.Add(-24*time.Hour)) {
		t.Error("слот ещё не наступил, а скан разрешён")
	}
	if !scanDue(day, parsed("0 4 * * *"), day.Add(-24*time.Hour)) {
		t.Error("слот наступил, а скан не разрешён")
	}
	// Первого запуска ждём слот, а не бежим сразу.
	if scanDue(day.Add(-time.Hour), parsed("0 4 * * *"), day.Add(-2*time.Hour)) {
		t.Error("скан разрешён до первого слота")
	}
}

// Плановое сканирование: когда слот наступил, шаг расписания сам запускает
// скан в фоне и импортирует книгу; пока слот не наступил — не запускает.
func TestScanTickStartsScan(t *testing.T) {
	srv, st, root := backupTestServer(t)
	ctx := context.Background()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	book := "<FictionBook><description><title-info><book-title>Плановая</book-title></title-info></description></FictionBook>"
	if err := os.WriteFile(filepath.Join(root, "one.fb2"), []byte(book), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, scanPathsKey, `["`+root+`"]`, 0); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, scanScheduleKey, "0 4 * * *", 0); err != nil {
		t.Fatal(err)
	}
	// Процесс запущен в 03:00, сканирований ещё не было: слот 4:00 впереди.
	srv.bootAt = time.Date(2027, 3, 10, 3, 0, 0, 0, time.Local)
	srv.scanTick(ctx, time.Date(2027, 3, 10, 3, 59, 0, 0, time.Local))
	if srv.scan.snapshot().Running {
		t.Fatal("сканирование запущено до наступления слота")
	}
	if _, ok := loadScanSummary(ctx, st); ok {
		t.Fatal("скан прошёл до наступления слота")
	}

	// Слот наступил — скан пошёл и импортировал книгу.
	srv.scanTick(ctx, time.Date(2027, 3, 10, 4, 0, 0, 0, time.Local))
	deadline := time.Now().Add(20 * time.Second)
	for srv.scan.snapshot().Running {
		if time.Now().After(deadline) {
			t.Fatal("плановое сканирование не завершилось за 20 с")
		}
		time.Sleep(50 * time.Millisecond)
	}
	sum, ok := loadScanSummary(ctx, st)
	if !ok {
		t.Fatal("итог планового сканирования не записан")
	}
	// Слот уже отработан: через минуту после прогона новый скан не нужен.
	started, perr := time.Parse(time.RFC3339, sum.StartedAt)
	if perr != nil {
		t.Fatalf("время прогона не разобрано: %v", perr)
	}
	srv.scanTick(ctx, started.Add(time.Minute))
	if srv.scan.snapshot().Running {
		t.Error("скан запущен повторно в тот же слот")
	}
}

// Плановый запуск без доступных каталогов: скан не идёт, а в журнал
// пишется предупреждение не чаще раза в час.
func TestScanTickNoDirs(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	if err := st.SetSetting(ctx, scanPathsKey, `["/no/such/dir"]`, 0); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, scanScheduleKey, "0 4 * * *", 0); err != nil {
		t.Fatal(err)
	}
	srv.bootAt = time.Date(2027, 3, 10, 3, 0, 0, 0, time.Local)
	now := time.Date(2027, 3, 10, 4, 0, 0, 0, time.Local)
	srv.scanTick(ctx, now)
	if srv.scan.snapshot().Running {
		t.Fatal("скан запущен без доступных каталогов")
	}
	if srv.scanScheduleWarned(now) {
		t.Error("предупреждение о неудачном плановом запуске написано дважды за час")
	}
	if !srv.scanScheduleWarned(now.Add(61 * time.Minute)) {
		t.Error("через час предупреждение не написано")
	}
}
