package web

import (
	"context"
	"encoding/json"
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
	"github.com/iAHTOH/eopds/internal/store"
)

// backupDue: расписание автоматических копий.
func TestBackupDue(t *testing.T) {
	day := time.Date(2027, 3, 10, 4, 0, 0, 0, time.Local)
	cases := []struct {
		name     string
		now      time.Time
		interval int
		hour     int
		last     time.Time
		want     bool
	}{
		{"выключено", day, 0, 4, time.Time{}, false},
		{"первый прогон сразу", day, 24, 4, time.Time{}, true},
		{"суточный: нужный час и интервал", day, 24, 4, day.Add(-25 * time.Hour), true},
		{"суточный: не тот час", day.Add(2 * time.Hour), 24, 4, day.Add(-24 * time.Hour), false},
		{"суточный: интервал не прошёл", day, 24, 4, day.Add(-2 * time.Hour), false},
		{"каждые 6 часов: час не важен", day.Add(30 * time.Minute), 6, 4, day.Add(-7 * time.Hour), true},
		{"каждые 6 часов: рано", day, 6, 4, day.Add(-5 * time.Hour), false},
	}
	for _, c := range cases {
		if got := backupDue(c.now, c.interval, c.hour, c.last); got != c.want {
			t.Errorf("%s: backupDue=%v, ожидалось %v", c.name, got, c.want)
		}
	}
}

// Страница раздела отдаётся администратору и содержит форму и кнопки.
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
		`name="volume_mb"`,
		`name="interval_hours"`,
		`id="bk-progress"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("на странице нет %q", want)
		}
	}
	if strings.Contains(body, `action="/settings/backup/keys"`) {
		t.Error("кнопка ключей не должна показываться, когда книг без ключа нет")
	}
}

// Сохранение настроек: значения в БД, пароль не сбрасывается пустым полем.
func TestBackupSaveSettings(t *testing.T) {
	srv, st := newTestServer(t)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	dir := t.TempDir()
	w := do(t, srv, http.MethodPost, "/settings/backup/save", url.Values{
		"dir":            {dir},
		"password":       {"secret"},
		"volume_mb":      {"512"},
		"interval_hours": {"24"},
		"hour":           {"3"},
	}, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("код %d", w.Code)
	}
	ctx := context.Background()
	for key, want := range map[string]string{
		backupDirKey: dir, backupPasswordKey: "secret",
		backupVolumeMBKey: "512", backupIntervalKey: "24", backupHourKey: "3",
	} {
		got, err := st.GetSetting(ctx, key)
		if err != nil || got != want {
			t.Errorf("настройка %s = %q, ожидалось %q (%v)", key, got, want, err)
		}
	}
	// Пустое поле пароля — «не менять»: шифрование сохраняется.
	w = do(t, srv, http.MethodPost, "/settings/backup/save", url.Values{
		"dir": {dir}, "password": {""}, "volume_mb": {"256"}, "interval_hours": {"0"}, "hour": {"5"},
	}, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("код %d", w.Code)
	}
	if got, _ := st.GetSetting(ctx, backupPasswordKey); got != "secret" {
		t.Errorf("пароль сброшен пустым полем: %q", got)
	}
	// Явная галочка «убрать пароль» — сбрасывает.
	do(t, srv, http.MethodPost, "/settings/backup/save", url.Values{
		"dir": {dir}, "password": {""}, "password_clear": {"1"}, "volume_mb": {"256"}, "interval_hours": {"0"}, "hour": {"5"},
	}, hdr)
	if got, _ := st.GetSetting(ctx, backupPasswordKey); got != "" {
		t.Errorf("пароль не сброшен по галочке: %q", got)
	}
}

// backupTestServer — сервер с каталогами библиотеки и копий во временном
// каталоге: нужен для настоящего прогона копирования.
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

// Прогон копии по кнопке: в фоне создаётся том, статус показывает завершение.
func TestBackupRunCreatesVolume(t *testing.T) {
	srv, st, root := backupTestServer(t)
	ctx := context.Background()
	text := "<FictionBook>книга для копии</FictionBook>"
	if err := os.MkdirAll(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dir", "one.fb2"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ImportBook(ctx, store.IngestBook{
		RelPath: "dir", BookPath: "dir", Filename: "one.fb2", Format: "fb2",
		Size: int64(len(text)), Title: "Книга", ContentKey: "k1:one",
	}); err != nil {
		t.Fatal(err)
	}
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	w := do(t, srv, http.MethodPost, "/settings/backup/run", nil, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/backup/run: %d", w.Code)
	}
	// Ждём завершения фоновой операции.
	deadline := time.Now().Add(10 * time.Second)
	var view backupStatusView
	for {
		resp := do(t, srv, http.MethodGet, "/settings/backup/status", nil, hdr)
		if resp.Code != http.StatusOK {
			t.Fatalf("статус: %d", resp.Code)
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &view); err != nil {
			t.Fatalf("статус не разобран: %v", err)
		}
		if !view.Running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("копирование не завершилось за 10 с")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if view.Error != "" {
		t.Fatalf("копирование с ошибкой: %s", view.Error)
	}
	if view.Result == nil || view.Result.BooksCopied != 1 {
		t.Fatalf("итог копирования: %+v", view.Result)
	}
	// Том и описание появились в каталоге по умолчанию (<config>/bak).
	bak := srv.cfg.BackupStorage()
	for _, name := range []string{"books-0001.zip", "books-0001.json"} {
		if _, err := os.Stat(filepath.Join(bak, name)); err != nil {
			t.Errorf("нет файла %s: %v", name, err)
		}
	}
	// Страница показывает том и итог прогона.
	w = do(t, srv, http.MethodGet, "/settings?sec=backup", nil, hdr)
	body := w.Body.String()
	for _, want := range []string{"books-0001.zip", "bk-progress"} {
		if !strings.Contains(body, want) {
			t.Errorf("на странице нет %q", want)
		}
	}
}
