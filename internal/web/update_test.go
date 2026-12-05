package web

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	selfupdater "github.com/iAHTOH/go-selfupdater"

	"github.com/iAHTOH/eopds/internal/account/auth"
	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/store"
)

// TestUpdateDataDisabled: при EOPDS_UPDATE_CHECK_INTERVAL=0 апдейтер не
// создаётся, страница настроек сообщает об отключении, а API отвечает 200
// со статусом enabled=false и 409 на действия.
func TestUpdateDataDisabled(t *testing.T) {
	rootSrv := newUpdateTestServer(t, 0)
	if rootSrv.getUpdater() != nil {
		t.Fatal("апдейтер не должен создаваться при выключенной проверке")
	}

	st, ok := rootSrv.UpdateStatus()
	if ok {
		t.Fatal("UpdateStatus должен вернуть ok=false")
	}
	if st.CurrentVersion == "" {
		t.Error("CurrentVersion должен быть заполнен даже без апдейтера")
	}

	// API статуса — 200 с enabled=false.
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	w := do(t, rootSrv, http.MethodGet, "/api/admin/update", nil, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("status: got %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, `"enabled":false`) {
		t.Errorf("ожидалось enabled=false, получено %s", body)
	}
	// Применение при выключенной проверке — 409.
	w = do(t, rootSrv, http.MethodPost, "/api/admin/update/apply", url.Values{}, hdr)
	if w.Code != http.StatusConflict {
		t.Errorf("apply: ожидался 409, получен %d", w.Code)
	}
}

// TestUpdateEndpointsRequireAdmin: эндпоинты доступны только администратору.
func TestUpdateEndpointsRequireAdmin(t *testing.T) {
	srv := newUpdateTestServer(t, config.DefaultUpdateCheckInterval)
	// Без входа — редирект на /login.
	w := do(t, srv, http.MethodGet, "/api/admin/update", nil, nil)
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/login") {
		t.Fatalf("ожидался редирект на /login, получен %d %q", w.Code, w.Header().Get("Location"))
	}
	// Читатель — 403.
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("reader", "password")}
	w = do(t, srv, http.MethodGet, "/api/admin/update", nil, hdr)
	if w.Code != http.StatusForbidden {
		t.Errorf("reader: ожидался 403, получен %d", w.Code)
	}
}

// TestUpdateStatusHandlerAdmin: администратор получает снимок статуса.
func TestUpdateStatusHandlerAdmin(t *testing.T) {
	srv := newUpdateTestServer(t, config.DefaultUpdateCheckInterval)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	w := do(t, srv, http.MethodGet, "/api/admin/update", nil, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("ожидался 200, получен %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, key := range []string{`"current_version"`, `"in_container"`, `"can_self_update"`} {
		if !strings.Contains(body, key) {
			t.Errorf("в ответе нет поля %s: %s", key, body)
		}
	}
}

// TestUpdateSettingsPage: страница «Обновления» рендерится для админа
// и показывает текущую версию; редирект /settings/update ведёт в раздел.
func TestUpdateSettingsPage(t *testing.T) {
	srv := newUpdateTestServer(t, config.DefaultUpdateCheckInterval)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}

	w := do(t, srv, http.MethodGet, "/settings?sec=updates", nil, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("страница: ожидался 200, получен %d", w.Code)
	}
	// Разметка раздела: блок статуса и кнопки действий (+ заголовок перевода
	// в локали по умолчанию — английской, если не передан ?lang).
	body := w.Body.String()
	for _, want := range []string{"upd-status", "upd-row", "Current version", "/settings/update/check"} {
		if !strings.Contains(body, want) {
			t.Errorf("страница не содержит %q", want)
		}
	}
	// Локализация: при ?lang=ru заголовок раздела на русском.
	w = do(t, srv, http.MethodGet, "/settings?sec=updates&lang=ru", nil, hdr)
	if !strings.Contains(w.Body.String(), "Версия сервиса и обновление до новой версии") {
		t.Errorf("страница не локализована на русский")
	}

	w = do(t, srv, http.MethodGet, "/settings/update", nil, hdr)
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "sec=updates") {
		t.Errorf("/settings/update: ожидался редирект на sec=updates, получен %d %q", w.Code, w.Header().Get("Location"))
	}
}

// TestUpdatePageCheckDisabled: кнопка «Проверить» при выключенной проверке
// возвращает редирект с ?upd=disabled.
func TestUpdatePageCheckDisabled(t *testing.T) {
	srv := newUpdateTestServer(t, 0)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	w := do(t, srv, http.MethodPost, "/settings/update/check", url.Values{}, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("ожидался редирект, получен %d", w.Code)
	}
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "upd=disabled") {
		t.Errorf("ожидался upd=disabled, получен %q", loc)
	}
}

// TestUpdateErrorCode: коды ошибок апдейтера переводятся в машинные коды UI.
func TestUpdateErrorCode(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{selfupdater.ErrInContainer, "in_container"},
		{selfupdater.ErrNotWritable, "not_writable"},
		{selfupdater.ErrNoUpdate, "no_update"},
		{selfupdater.ErrUpdateInProgress, "busy"},
		{errors.New("network down"), "failed"},
	}
	for _, c := range cases {
		if got := updateErrorCode(c.err); got != c.want {
			t.Errorf("updateErrorCode(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}

// TestStatusRecorder: рекордер фиксирует код 200 при первом Write.
func TestStatusRecorder(t *testing.T) {
	base := &recorderStub{header: http.Header{}}
	rec := &statusRecorder{ResponseWriter: base}
	if _, err := rec.Write([]byte("ok")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if rec.status != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.status)
	}
}

// recorderStub — минимальный ResponseWriter для проверки statusRecorder.
type recorderStub struct {
	header http.Header
}

func (r *recorderStub) Header() http.Header         { return r.header }
func (r *recorderStub) Write(b []byte) (int, error) { return len(b), nil }
func (r *recorderStub) WriteHeader(int)             {}

// newUpdateTestServer создаёт сервер с БД в памяти, root-администратором и
// читателем, заданным периодом проверки обновлений и пишущим в io.Discard.
func newUpdateTestServer(t *testing.T, interval time.Duration) *Server {
	t.Helper()
	cfg := config.Config{
		DBType:              config.DBSQLite,
		DBPath:              "file:updtest" + strconv.FormatInt(time.Now().UnixNano(), 36) + "?mode=memory&cache=shared",
		ConfigDir:           t.TempDir(),
		UpdateCheckInterval: interval,
	}
	srv, err := New(cfg, discardLogger())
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
		t.Fatalf("hash: %v", err)
	}
	if _, err := st.CreateRootAdmin(context.Background(), "root", hash, ""); err != nil {
		t.Fatalf("create root: %v", err)
	}
	if _, err := st.CreateManagedUser(context.Background(), "reader", "", hash, "reader", false); err != nil {
		t.Fatalf("create reader: %v", err)
	}
	srv.SetStore(st)
	return srv
}

// discardLogger — логгер, отбрасывающий вывод (чтобы тесты не шумели).
func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// TestUpdateRestartPollScript: страница после применения (?upd=applied)
// содержит скрипт-наблюдатель, который ждёт подъёма НОВОГО процесса по
// смене instance/commit из /api/health и НЕ перезагружает страницу (reload
// давал лишнюю нагрузку/генерацию обложек). По завершении убирает ?upd=applied.
func TestUpdateRestartPollScript(t *testing.T) {
	srv := newUpdateTestServer(t, config.DefaultUpdateCheckInterval)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	w := do(t, srv, http.MethodGet, "/settings?sec=updates&upd=applied", nil, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("ожидался 200, получен %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{
		"var beforeInstance = ",
		"st.instance !== beforeInstance", // ждём смены процесса (instance)
		"var beforeCommit = ",
		"st.commit !== beforeCommit", // запасной маркер — commit
		"history.replaceState",       // убираем ?upd=applied
		"searchParams.delete('upd')",
		"id=\"upd-restart\"",
		"data-updated=",     // текст «Обновлено до %s»
		"data-timeout=",     // текст таймаута
		"cache: 'no-store'", // ответ /api/health не должен кэшироваться
	} {
		if !strings.Contains(body, want) {
			t.Errorf("скрипт наблюдателя не содержит %q", want)
		}
	}
	// Страница НЕ должна перезагружаться целиком.
	if strings.Contains(body, "location.reload()") {
		t.Errorf("не должно быть location.reload() — обновляем без перезагрузки")
	}
	// Значение beforeInstance не должно быть пустым (иначе сравнение ломается).
	if strings.Contains(body, "var beforeInstance = \"\";") {
		t.Errorf("beforeInstance пустой — сравнение процесса сломано")
	}
	// /api/health отдаёт instance и запрещает кэш.
	h := do(t, srv, http.MethodGet, "/api/health", nil, nil)
	if h.Code != http.StatusOK || !strings.Contains(h.Body.String(), `"instance":"`) {
		t.Fatalf("/api/health: %d %s", h.Code, h.Body.String())
	}
	if cc := h.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("/api/health: Cache-Control = %q, ожидался no-store", cc)
	}
}
