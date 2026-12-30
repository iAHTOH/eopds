package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/account/auth"
	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/platform/cron"
	"github.com/iAHTOH/eopds/internal/service/backup"
	"github.com/iAHTOH/eopds/internal/store"
)

// Подробные описания из раздела убраны: вместо них — ссылки на главу
// руководства (там же расписание, формат файла и порядок восстановления).
func TestBackupPageLinksToGuide(t *testing.T) {
	srv, _ := newTestServer(t)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	w := do(t, srv, http.MethodGet, "/settings?sec=backup", nil, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /settings?sec=backup: %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{
		`href="/help/admin/backup#settings-backup"`,
		`href="/help/admin/backup#restore"`,
		`href="/help/admin/backup#schedule"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("на странице нет ссылки %q", want)
		}
	}
	// Длинных описаний «что в копии» и «что делает восстановление» на
	// странице больше нет — они живут в руководстве.
	for _, gone := range []string{
		"пользователи, полки, закладки",
		"страховочная копия",
		"Сессии сбрасываются",
	} {
		if strings.Contains(body, gone) {
			t.Errorf("на странице остался длинный текст: %q", gone)
		}
	}
}

// backupDue: расписание автоматических копий по выражению cron.
func TestBackupDue(t *testing.T) {
	day := time.Date(2027, 3, 10, 4, 0, 0, 0, time.Local)
	parsed := func(spec string) *cron.Schedule {
		sc, err := cron.Parse(spec)
		if err != nil {
			t.Fatalf("разбор %q: %v", spec, err)
		}
		return &sc
	}
	cases := []struct {
		name string
		now  time.Time
		spec string
		base time.Time
		want bool
	}{
		{"выключено", day, "", day.Add(-time.Hour), false},
		{"слот наступил", day, "0 4 * * *", day.Add(-24 * time.Hour), true},
		{"слот ещё не наступил", day.Add(-time.Minute), "0 4 * * *", day.Add(-24 * time.Hour), false},
		{"первого прогона ждём слот, а не сразу", day.Add(-30 * time.Minute), "0 4 * * *", day.Add(-time.Hour), false},
		{"через шесть часов", day.Add(2 * time.Hour), "0 */6 * * *", day, true},
		{"через шесть часов: рано", day.Add(30 * time.Minute), "0 */6 * * *", day, false},
		{"раз в неделю по воскресеньям", time.Date(2027, 3, 14, 4, 0, 0, 0, time.Local), "0 4 * * 0",
			time.Date(2027, 3, 7, 4, 0, 0, 0, time.Local), true},
		{"раз в неделю: не воскресенье", day, "0 4 * * 0", day.Add(-24 * time.Hour), false},
		{"без точки отсчёта", day, "0 4 * * *", time.Time{}, false},
	}
	for _, c := range cases {
		var sched *cron.Schedule
		if c.spec != "" {
			sched = parsed(c.spec)
		}
		if got := backupDue(c.now, sched, c.base); got != c.want {
			t.Errorf("%s: backupDue=%v, ожидалось %v", c.name, got, c.want)
		}
	}
}

// Плановый запуск: когда слот расписания наступил, шаг расписания сам
// запускает копирование в фоне; пока слот не наступил — не запускает.
func TestBackupTickStartsCopy(t *testing.T) {
	srv, st, _ := backupTestServer(t)
	ctx := context.Background()
	if err := st.SetSetting(ctx, backupScheduleKey, "0 4 * * *", 0); err != nil {
		t.Fatal(err)
	}
	// Процесс запущен в 03:00, прогонов ещё не было: слот 4:00 впереди.
	srv.bootAt = time.Date(2027, 3, 10, 3, 0, 0, 0, time.Local)
	srv.backupTick(ctx, time.Date(2027, 3, 10, 3, 59, 0, 0, time.Local))
	if srv.backup.snapshot().Running {
		t.Fatal("копия запущена до наступления слота")
	}
	// Слот наступил — копия пошла (в фоне), и она плановая.
	srv.backupTick(ctx, time.Date(2027, 3, 10, 4, 0, 0, 0, time.Local))
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	view := waitBackupOperation(t, srv, hdr)
	if view.Error != "" {
		t.Fatalf("плановая копия с ошибкой: %s", view.Error)
	}
	last, ok := loadBackupLastRun(ctx, st)
	if !ok {
		t.Fatal("итог планового прогона не записан")
	}
	if last.Trigger != "schedule" {
		t.Errorf("признак запуска: %q, ожидалось schedule", last.Trigger)
	}
}

// Страница раздела отдаётся администратору и содержит форму, кнопки и
// форму восстановления.
func TestBackupPageRenders(t *testing.T) {
	srv, _ := newTestServer(t)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	w := do(t, srv, http.MethodGet, "/settings?sec=backup", nil, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /settings?sec=backup: %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{
		`action="/settings/backup/save"`,
		`action="/settings/backup/run"`,
		`action="/settings/backup/verify"`,
		`name="schedule"`,
		`placeholder="0 3 * * *"`,
		`/help/admin/backup#schedule`,
		`id="bk-progress"`,
		// Расписание не задано — так и написано.
		"Schedule is off.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("на странице нет %q", want)
		}
	}
	// Двух полей «интервал» и «час» больше нет.
	for _, gone := range []string{`name="interval_hours"`, `name="hour"`} {
		if strings.Contains(body, gone) {
			t.Errorf("на странице осталось поле %q", gone)
		}
	}
	if strings.Contains(body, `name="volume_mb"`) {
		t.Error("предела размера тома больше нет: книги в копию не входят")
	}
}

func TestBackupHintsAreQuestionTooltips(t *testing.T) {
	srv, _, _ := backupTestServer(t)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	// Сделаем копию, чтобы на странице появилась и таблица с заголовком «Файл».
	if w := do(t, srv, http.MethodPost, "/settings/backup/run", nil, hdr); w.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/backup/run: %d", w.Code)
	}
	if view := waitBackupOperation(t, srv, hdr); view.Error != "" {
		t.Fatalf("копирование с ошибкой: %s", view.Error)
	}
	w := do(t, srv, http.MethodGet, "/settings?sec=backup", nil, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /settings?sec=backup: %d", w.Code)
	}
	body := html.UnescapeString(w.Body.String())
	for _, want := range []string{
		`data-tip="Directory for backup copies (default: /config/bak inside the container)."`,
		`data-tip="If set, copy contents are encrypted (scrypt + AES-256-GCM) and open only with this password; leave empty for no encryption. The .eopds file stays an archive in both cases."`,
		`data-tip="Five-field cron: minute hour day month weekday. Empty turns the schedule off. Examples: 0 3 * * * — every day at 3:00, 0 */6 * * * — every 6 hours, 30 2 * * 0 — Sundays at 2:30. Time is the server clock; inside a container it is usually UTC."`,
		`data-tip="Copy file name: the date and time the copy was made (UTC)"`,
		`id="bk-dir-input"`,
		`id="bk-password-input"`,
		`id="bk-schedule-input"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("на странице резервного копирования нет %q", want)
		}
	}
	for _, gone := range []string{
		`<p class="muted small">Directory for backup copies`,
		`<p class="muted small">If set, copy contents are encrypted`,
		`<p class="muted small">Five-field cron`,
		`<th title="Copy file name`,
	} {
		if strings.Contains(body, gone) {
			t.Errorf("описание должно быть скрыто под вопросом, а не показано: %q", gone)
		}
	}
	// Кнопка сохранения — обычная компактная, а не на всю ширину формы.
	if !strings.Contains(body, `<button type="submit" class="btn">Save settings</button>`) ||
		strings.Contains(body, `<button type="submit" class="btn btn-primary">Save settings</button>`) {
		t.Error("кнопка «Сохранить настройки» должна быть компактной, а не на всю ширину")
	}
}

// Сохранение настроек: значения в БД, пароль не сбрасывается пустым полем.
func TestBackupSaveSettings(t *testing.T) {
	srv, st := newTestServer(t)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	dir := t.TempDir()
	w := do(t, srv, http.MethodPost, "/settings/backup/save", url.Values{
		"dir":      {dir},
		"password": {"secret"},
		"schedule": {"  0   3 *  *  * "},
	}, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("код %d", w.Code)
	}
	ctx := context.Background()
	for key, want := range map[string]string{
		backupDirKey: dir, backupPasswordKey: "secret",
		// Лишние пробелы убраны, выражение сохранено как есть.
		backupScheduleKey: "0 3 * * *",
	} {
		got, err := st.GetSetting(ctx, key)
		if err != nil || got != want {
			t.Errorf("настройка %s = %q, ожидалось %q (%v)", key, got, want, err)
		}
	}
	// Страница показывает ближайший запуск по сохранённому расписанию.
	w = do(t, srv, http.MethodGet, "/settings?sec=backup", nil, hdr)
	if !strings.Contains(w.Body.String(), "Next run:") {
		t.Error("страница не показала ближайшую копию")
	}

	// Неверное выражение не сохраняется: прежнее расписание на месте, а
	// плашка говорит, в каком поле ошибка.
	for _, bad := range []struct{ spec, field string }{
		{"0 3 * *", "count"},
		{"60 3 * * *", "minute"},
		{"0 25 * * *", "hour"},
		{"0 0 30 2 *", "dom"},
	} {
		w = do(t, srv, http.MethodPost, "/settings/backup/save", url.Values{
			"dir": {dir}, "schedule": {bad.spec},
		}, hdr)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("код %d", w.Code)
		}
		loc := w.Header().Get("Location")
		if !strings.Contains(loc, "bk=schedule_bad") || !strings.Contains(loc, "bkf="+bad.field) {
			t.Errorf("%q: редирект %q, ожидалась плашка с полем %s", bad.spec, loc, bad.field)
		}
		if got, _ := st.GetSetting(ctx, backupScheduleKey); got != "0 3 * * *" {
			t.Errorf("%q: расписание перезаписано на %q", bad.spec, got)
		}
	}
	// Плашка с ошибкой показывает пояснение поля.
	w = do(t, srv, http.MethodGet, "/settings?sec=backup&bk=schedule_bad&bkf=minute", nil, hdr)
	body := w.Body.String()
	if !strings.Contains(body, "Bad minute field") {
		t.Error("плашка не поясняет, что ошибка в поле «минуты»")
	}
	if !strings.Contains(body, "The schedule could not be parsed") &&
		!strings.Contains(body, "the expression could not be parsed") {
		t.Error("плашка не сообщает, что расписание не сохранено")
	}

	// Пустое поле пароля — «не менять»: шифрование сохраняется.
	w = do(t, srv, http.MethodPost, "/settings/backup/save", url.Values{
		"dir": {dir}, "password": {""}, "schedule": {""},
	}, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("код %d", w.Code)
	}
	if got, _ := st.GetSetting(ctx, backupPasswordKey); got != "secret" {
		t.Errorf("пароль сброшен пустым полем: %q", got)
	}
	// Пустое поле расписания — расписание выключено.
	if got, _ := st.GetSetting(ctx, backupScheduleKey); got != "" {
		t.Errorf("расписание не выключено пустым полем: %q", got)
	}
	w = do(t, srv, http.MethodGet, "/settings?sec=backup", nil, hdr)
	if !strings.Contains(w.Body.String(), "Schedule is off.") {
		t.Error("страница не показала, что расписание выключено")
	}
	// Явная галочка «убрать пароль» — сбрасывает.
	do(t, srv, http.MethodPost, "/settings/backup/save", url.Values{
		"dir": {dir}, "password": {""}, "password_clear": {"1"}, "schedule": {""},
	}, hdr)
	if got, _ := st.GetSetting(ctx, backupPasswordKey); got != "" {
		t.Errorf("пароль не сброшен по галочке: %q", got)
	}
}

// backupTestServer — сервер с каталогами библиотеки и копий во временном
// каталоге: нужен для настоящих прогонов копирования и восстановления.
func backupTestServer(t *testing.T) (*Server, store.Store, string) {
	t.Helper()
	tmp := t.TempDir()
	cfg := config.Config{
		DBType:    config.DBSQLite,
		DBPath:    "file:bktest" + filepath.Base(t.TempDir()) + "?mode=memory&cache=shared",
		ConfigDir: filepath.Join(tmp, "config"),
		RootLib:   filepath.Join(tmp, "books"),
	}
	srv, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	st, err := store.Open(context.Background(), cfg, nopMigrationLogger{})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	hash, err := auth.HashPassword("password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateRootAdmin(context.Background(), "root", hash, ""); err != nil {
		t.Fatal(err)
	}
	srv.SetStore(st)
	return srv, st, filepath.Join(tmp, "books")
}

// waitBackupOperation ждёт завершения фоновой операции раздела.
func waitBackupOperation(t *testing.T, srv *Server, hdr map[string]string) backupStatusView {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		resp := do(t, srv, http.MethodGet, "/settings/backup/status", nil, hdr)
		if resp.Code != http.StatusOK {
			t.Fatalf("статус: %d", resp.Code)
		}
		var view backupStatusView
		if err := json.Unmarshal(resp.Body.Bytes(), &view); err != nil {
			t.Fatalf("статус не разобран: %v", err)
		}
		if !view.Running {
			return view
		}
		if time.Now().After(deadline) {
			t.Fatal("фоновая операция не завершилась за 15 с")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Прогон копии по кнопке: в фоне создаётся файл копии пользовательских
// данных, статус показывает завершение, страница — файл в списке.
func TestBackupRunCreatesCopy(t *testing.T) {
	srv, st, root := backupTestServer(t)
	ctx := context.Background()
	text := "<FictionBook>книга для копии</FictionBook>"
	if err := os.MkdirAll(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dir", "one.fb2"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := st.ImportBook(ctx, store.IngestBook{
		RelPath: "dir", BookPath: "dir", Filename: "one.fb2", Format: "fb2",
		Size: int64(len(text)), Title: "Книга", ContentKey: "k1:one",
	})
	if err != nil {
		t.Fatal(err)
	}
	rootID := rootUserID(t, st)
	if err := st.AddToShelf(ctx, rootID, res.BookID); err != nil {
		t.Fatal(err)
	}
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	w := do(t, srv, http.MethodPost, "/settings/backup/run", nil, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/backup/run: %d", w.Code)
	}
	view := waitBackupOperation(t, srv, hdr)
	if view.Error != "" {
		t.Fatalf("копирование с ошибкой: %s", view.Error)
	}
	if view.Result == nil || view.Result.Books != 1 {
		t.Fatalf("итог копирования: %+v", view.Result)
	}
	// Файл копии появился в каталоге по умолчанию (<config>/bak).
	bak := srv.cfg.BackupStorage()
	copies, err := backup.List(bak)
	if err != nil {
		t.Fatal(err)
	}
	if len(copies) != 1 {
		t.Fatalf("копий в каталоге: %d, ожидалась 1", len(copies))
	}
	if copies[0].Books != 1 || copies[0].Rows == 0 {
		t.Fatalf("описание копии: %+v", copies[0])
	}
	// Страница показывает имя копии без расширения и форму восстановления;
	// полное имя файла уходит в ссылку скачивания.
	display := backup.DisplayName(copies[0].Name)
	w = do(t, srv, http.MethodGet, "/settings?sec=backup", nil, hdr)
	body := w.Body.String()
	for _, want := range []string{display, "bk-progress", `name="confirm"`,
		// Галочка выбора копии и кнопки для выбранных под таблицей.
		`class="bk-item" name="name" value="` + copies[0].Name + `"`,
		`id="bk-all"`, `formaction="/settings/backup/download"`,
		`formaction="/settings/backup/delete"`, "Download selected", "Delete selected"} {
		if !strings.Contains(body, want) {
			t.Errorf("на странице нет %q", want)
		}
	}
	if strings.Contains(body, ">"+copies[0].Name+"<") {
		t.Error("в таблице копий видно расширение файла")
	}
	// Лишних колонок нет: ни «Создана» (дата в имени файла), ни
	// «Пользователей», ни «Книг в копии».
	for _, col := range []string{"Created", "Users", "Books in the copy", "Actions"} {
		if strings.Contains(body, ">"+col+"</th>") {
			t.Errorf("в таблице копий осталась колонка %q", col)
		}
	}
}

// Восстановление: полка и книга-скелет возвращаются из копии, лишние
// данные, появившиеся после копии, исчезают, страховочная копия создана.
func TestBackupRestoreRoundTrip(t *testing.T) {
	srv, st, root := backupTestServer(t)
	ctx := context.Background()
	mkBook := func(name, key string) int64 {
		if err := os.MkdirAll(filepath.Join(root, "dir"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "dir", name), []byte("<FictionBook/>"), 0o644); err != nil {
			t.Fatal(err)
		}
		r, err := st.ImportBook(ctx, store.IngestBook{
			RelPath: "dir", BookPath: "dir", Filename: name, Format: "fb2",
			Size: 14, Title: "Книга", ContentKey: key,
		})
		if err != nil {
			t.Fatal(err)
		}
		return r.BookID
	}
	rootID := rootUserID(t, st)
	bookID := mkBook("one.fb2", "k1:one")
	if err := st.AddToShelf(ctx, rootID, bookID); err != nil {
		t.Fatal(err)
	}

	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	// Копия состояния «полка с книгой».
	if w := do(t, srv, http.MethodPost, "/settings/backup/run", nil, hdr); w.Code != http.StatusSeeOther {
		t.Fatalf("POST run: %d", w.Code)
	}
	if view := waitBackupOperation(t, srv, hdr); view.Error != "" {
		t.Fatalf("копирование: %s", view.Error)
	}
	bak := srv.cfg.BackupStorage()
	copies, err := backup.List(bak)
	if err != nil || len(copies) != 1 {
		t.Fatalf("копии: %v %v", copies, err)
	}
	name := copies[0].Name

	// После копии библиотека изменилась: полка пуста, появилась вторая книга.
	if err := st.RemoveFromShelf(ctx, rootID, bookID); err != nil {
		t.Fatal(err)
	}
	extraID := mkBook("two.fb2", "k2:two")
	if err := st.AddToShelf(ctx, rootID, extraID); err != nil {
		t.Fatal(err)
	}

	// Без подтверждения восстановление не запускается.
	w := do(t, srv, http.MethodPost, "/settings/backup/restore", url.Values{"name": {name}}, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST restore без подтверждения: %d", w.Code)
	}
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "bk=restore_confirm") {
		t.Fatalf("ожидался отказ без подтверждения, получено %q", loc)
	}
	if n, _ := st.CountShelf(ctx, rootID); n != 1 {
		t.Fatalf("полка изменилась без подтверждения: %d", n)
	}

	// С подтверждением — восстанавливаем.
	w = do(t, srv, http.MethodPost, "/settings/backup/restore", url.Values{
		"name": {name}, "confirm": {"1"},
	}, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST restore: %d", w.Code)
	}
	view := waitBackupOperation(t, srv, hdr)
	if view.Error != "" {
		t.Fatalf("восстановление: %s", view.Error)
	}
	if view.Restored == nil || view.Restored.Users != 1 || view.Restored.Books != 1 {
		t.Fatalf("итог восстановления: %+v", view.Restored)
	}
	if view.Restored.Safety == "" {
		t.Error("страховочная копия не сделана")
	}

	// Полка снова указывает на первую книгу (по ключу содержимого), второй
	// книги в копии не было — её нет и после восстановления.
	page, err := st.ShelfBooks(ctx, rootID, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("книг на полке после восстановления: %d, ожидалась 1", len(page.Items))
	}
	if page.Items[0].ID != bookID {
		t.Errorf("полка указывает на книгу %d, ожидалась %d", page.Items[0].ID, bookID)
	}
	// Книга, появившаяся после копии, остаётся: библиотека не сносится.
	if _, err := st.GetBook(ctx, extraID); err != nil {
		t.Errorf("книга библиотеки пропала при восстановлении: %v", err)
	}
	// Книга из копии на месте, ключ содержимого прежний: сканирование
	// подтянет в неё метаданные.
	saved, err := st.GetBook(ctx, bookID)
	if err != nil {
		t.Fatalf("книга из копии: %v", err)
	}
	if saved.Filename != "one.fb2" || saved.Path != "dir" {
		t.Errorf("скелет книги: путь %q, файл %q; ожидались dir и one.fb2", saved.Path, saved.Filename)
	}

	// Итог восстановления показан на странице раздела.
	w = do(t, srv, http.MethodGet, "/settings?sec=backup", nil, hdr)
	if body := w.Body.String(); !strings.Contains(body, "Restore finished") && !strings.Contains(body, "Восстановление завершено") {
		t.Error("на странице нет плашки об итоге восстановления")
	}
}

// rootUserID — id администратора root в тестовой базе.
func rootUserID(t *testing.T, st store.Store) int64 {
	t.Helper()
	users, err := st.ListUsers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range users {
		if u.Username == "root" {
			return u.ID
		}
	}
	t.Fatal("пользователь root не найден")
	return 0
}

// Итог проверки копий и ошибка операции видны на странице: и то, и другое
// приходит из фоновой операции, а страница перерисовывается после неё.
func TestBackupVerifyAndErrorOnPage(t *testing.T) {
	srv, _, _ := backupTestServer(t)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	// Копия есть: проверка проходит без замечаний.
	w := do(t, srv, http.MethodPost, "/settings/backup/run", nil, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/backup/run: %d", w.Code)
	}
	if view := waitBackupOperation(t, srv, hdr); view.Error != "" {
		t.Fatalf("копирование с ошибкой: %s", view.Error)
	}
	w = do(t, srv, http.MethodPost, "/settings/backup/verify", nil, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/backup/verify: %d", w.Code)
	}
	if view := waitBackupOperation(t, srv, hdr); view.Error != "" || len(view.Issues) != 0 {
		t.Fatalf("проверка: %+v", view)
	}
	w = do(t, srv, http.MethodGet, "/settings?sec=backup", nil, hdr)
	if !strings.Contains(w.Body.String(), "Verification passed: no issues.") {
		t.Error("страница не показала итог проверки")
	}

	// Битая копия: проверка сообщает о замечании, страница его показывает
	// (имя копии в интерфейсе — без расширения).
	dir := srv.cfg.BackupStorage()
	if err := os.WriteFile(filepath.Join(dir, "20200101-000000.eopds"), []byte("PK\x03\x04битый"), 0o644); err != nil {
		t.Fatal(err)
	}
	w = do(t, srv, http.MethodPost, "/settings/backup/verify", nil, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/backup/verify: %d", w.Code)
	}
	view := waitBackupOperation(t, srv, hdr)
	if len(view.Issues) != 1 {
		t.Fatalf("ожидалось одно замечание: %+v", view.Issues)
	}
	w = do(t, srv, http.MethodGet, "/settings?sec=backup", nil, hdr)
	body := w.Body.String()
	if !strings.Contains(body, "Verification issues") || !strings.Contains(body, "20200101-000000") {
		t.Error("страница не показала замечание проверки")
	}

	// Восстановление из битой копии: ошибка видна на странице.
	w = do(t, srv, http.MethodPost, "/settings/backup/restore", url.Values{
		"name":    {"20200101-000000.eopds"},
		"confirm": {"1"},
	}, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/backup/restore: %d", w.Code)
	}
	if view := waitBackupOperation(t, srv, hdr); view.Error == "" {
		t.Fatal("восстановление битой копии должно закончиться ошибкой")
	}
	w = do(t, srv, http.MethodGet, "/settings?sec=backup", nil, hdr)
	if !strings.Contains(w.Body.String(), "alert-err") {
		t.Error("страница не показала ошибку операции")
	}
}

// Скачивание копии: отдаётся тот же файл с именем в заголовке, постороннее
// имя отклоняется, пропавший файл — 404.
func TestBackupDownload(t *testing.T) {
	srv, _, _ := backupTestServer(t)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	if w := do(t, srv, http.MethodPost, "/settings/backup/run", nil, hdr); w.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/backup/run: %d", w.Code)
	}
	if view := waitBackupOperation(t, srv, hdr); view.Error != "" {
		t.Fatalf("копирование с ошибкой: %s", view.Error)
	}
	dir := srv.cfg.BackupStorage()
	copies, err := backup.List(dir)
	if err != nil || len(copies) != 1 {
		t.Fatalf("копии: %v %v", copies, err)
	}
	name := copies[0].Name
	if !strings.HasSuffix(name, ".eopds") {
		t.Fatalf("имя копии: %q, ожидался архив .eopds", name)
	}
	want, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}

	w := do(t, srv, http.MethodGet, "/settings/backup/download?name="+url.QueryEscape(name), nil, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("GET download: %d %s", w.Code, w.Body.String())
	}
	if got := w.Body.Bytes(); string(got) != string(want) {
		t.Errorf("скачан другой файл: %d байт вместо %d", len(got), len(want))
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, name) {
		t.Errorf("Content-Disposition: %q", cd)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/octet-stream" {
		t.Errorf("Content-Type: %q", ct)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control: %q", cc)
	}

	// Чужое имя: не файл копии, выход из каталога, пропавший файл.
	for _, bad := range []string{"passwd", "../config.json", "20200101-000000.txt", "eopds-users-20200101-000000.json"} {
		w = do(t, srv, http.MethodGet, "/settings/backup/download?name="+url.QueryEscape(bad), nil, hdr)
		if w.Code != http.StatusBadRequest {
			t.Errorf("имя %q: код %d, ожидался 400", bad, w.Code)
		}
	}
	w = do(t, srv, http.MethodGet, "/settings/backup/download?name=20200102-000000.eopds", nil, hdr)
	if w.Code != http.StatusNotFound {
		t.Errorf("пропавший файл: код %d, ожидался 404", w.Code)
	}
	// Пустое имя — обратно на страницу с плашкой «копии не выбраны».
	w = do(t, srv, http.MethodGet, "/settings/backup/download?name=", nil, hdr)
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "bk=none_selected") {
		t.Errorf("пустое имя: %d %q", w.Code, w.Header().Get("Location"))
	}

	// Вторая копия: две выбранные уходят одним zip-архивом с обоими файлами.
	if w := do(t, srv, http.MethodPost, "/settings/backup/run", nil, hdr); w.Code != http.StatusSeeOther {
		t.Fatalf("второй запуск: %d", w.Code)
	}
	if view := waitBackupOperation(t, srv, hdr); view.Error != "" {
		t.Fatalf("второе копирование с ошибкой: %s", view.Error)
	}
	copies, err = backup.List(dir)
	if err != nil || len(copies) != 2 {
		t.Fatalf("копий после второго запуска: %v %v", copies, err)
	}
	names := []string{copies[0].Name, copies[1].Name}
	form := url.Values{"name": names}
	w = do(t, srv, http.MethodPost, "/settings/backup/download", form, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("POST download: %d %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/zip" {
		t.Errorf("массовое скачивание: Content-Type %q", ct)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, ".zip") {
		t.Errorf("массовое скачивание: Content-Disposition %q", cd)
	}
	zr, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatalf("ответ не zip-архив: %v", err)
	}
	got := map[string]bool{}
	for _, f := range zr.File {
		got[f.Name] = true
	}
	for _, n := range names {
		if !got[n] {
			t.Errorf("в архиве нет копии %q (есть %v)", n, got)
		}
	}

	// Ничего не выбрано — обратно на страницу с плашкой, а не пустой файл.
	w = do(t, srv, http.MethodPost, "/settings/backup/download", url.Values{}, hdr)
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "bk=none_selected") {
		t.Errorf("скачивание без выбора: %d %q", w.Code, w.Header().Get("Location"))
	}
}

// Удаление копии из интерфейса: без подтверждения файл остаётся, с
// подтверждением — исчезает; посторонние файлы каталога не трогаются.
func TestBackupDelete(t *testing.T) {
	srv, _, _ := backupTestServer(t)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	if w := do(t, srv, http.MethodPost, "/settings/backup/run", nil, hdr); w.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/backup/run: %d", w.Code)
	}
	if view := waitBackupOperation(t, srv, hdr); view.Error != "" {
		t.Fatalf("копирование с ошибкой: %s", view.Error)
	}
	dir := srv.cfg.BackupStorage()
	copies, err := backup.List(dir)
	if err != nil || len(copies) != 1 {
		t.Fatalf("копии: %v %v", copies, err)
	}
	name := copies[0].Name
	// Посторонний файл в каталоге хранения удалить нельзя.
	foreign := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(foreign, []byte("не копия"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Копия отмечается галочкой, а «Скачать»/«Удалить» стоят под таблицей.
	w := do(t, srv, http.MethodGet, "/settings?sec=backup", nil, hdr)
	body := w.Body.String()
	for _, want := range []string{
		`class="bk-item" name="name" value="` + name + `"`,
		`formaction="/settings/backup/delete"`, `formaction="/settings/backup/download"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("на странице нет %q", want)
		}
	}

	// Без подтверждения файл остаётся.
	w = do(t, srv, http.MethodPost, "/settings/backup/delete", url.Values{"name": {name}}, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST delete без подтверждения: %d", w.Code)
	}
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "bk=delete_confirm") {
		t.Errorf("ожидался отказ без подтверждения, получено %q", loc)
	}
	if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
		t.Fatalf("копия исчезла без подтверждения: %v", err)
	}

	// Посторонний файл не удаляется даже с подтверждением.
	w = do(t, srv, http.MethodPost, "/settings/backup/delete", url.Values{
		"name": {"notes.txt"}, "confirm": {"1"},
	}, hdr)
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "bk=delete_no_name") {
		t.Errorf("посторонний файл: %q", loc)
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Errorf("посторонний файл удалён: %v", err)
	}

	// С подтверждением копия удаляется, страница сообщает об этом и её
	// больше нет в списке.
	w = do(t, srv, http.MethodPost, "/settings/backup/delete", url.Values{
		"name": {name}, "confirm": {"1"},
	}, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST delete: %d", w.Code)
	}
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "bk=deleted") {
		t.Errorf("редирект после удаления: %q", loc)
	}
	if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
		t.Fatalf("файл копии остался: %v", err)
	}
	w = do(t, srv, http.MethodGet, "/settings?sec=backup&bk=deleted", nil, hdr)
	body = w.Body.String()
	if !strings.Contains(body, "Copy deleted.") {
		t.Error("страница не показала, что копия удалена")
	}
	if strings.Contains(body, name) {
		t.Error("удалённая копия осталась в списке")
	}

	// Пропавший файл: понятная плашка, а не молчание.
	w = do(t, srv, http.MethodPost, "/settings/backup/delete", url.Values{
		"name": {name}, "confirm": {"1"},
	}, hdr)
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "bk=delete_missing") {
		t.Errorf("повторное удаление: %q", loc)
	}
}

// Удаление нескольких выбранных копий одной кнопкой: исчезают все
// отмеченные, а посторонний файл в каталоге остаётся.
func TestBackupDeleteSelected(t *testing.T) {
	srv, _, _ := backupTestServer(t)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	for i := 0; i < 2; i++ {
		if w := do(t, srv, http.MethodPost, "/settings/backup/run", nil, hdr); w.Code != http.StatusSeeOther {
			t.Fatalf("POST /settings/backup/run: %d", w.Code)
		}
		if view := waitBackupOperation(t, srv, hdr); view.Error != "" {
			t.Fatalf("копирование с ошибкой: %s", view.Error)
		}
	}
	dir := srv.cfg.BackupStorage()
	copies, err := backup.List(dir)
	if err != nil || len(copies) != 2 {
		t.Fatalf("копии: %v %v", copies, err)
	}
	foreign := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(foreign, []byte("не копия"), 0o644); err != nil {
		t.Fatal(err)
	}

	w := do(t, srv, http.MethodPost, "/settings/backup/delete", url.Values{
		"name":    {copies[0].Name, copies[1].Name, "notes.txt"},
		"confirm": {"1"},
	}, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST delete: %d", w.Code)
	}
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "bk=deleted") {
		t.Errorf("редирект после удаления: %q", loc)
	}
	left, err := backup.List(dir)
	if err != nil || len(left) != 0 {
		t.Fatalf("после удаления остались копии: %v %v", left, err)
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Errorf("посторонний файл удалён: %v", err)
	}
}
