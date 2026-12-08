package web

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/platform/logx"
	"github.com/iAHTOH/eopds/internal/store"
)

// TestLogLevelAppliesAtRuntime — уровень журнала, сохранённый из
// «Настройки → Журнал», применяется сразу: без перезапуска контейнера.
//
// Смысл теста в том, что slogLevel (LevelVar) и состояние сервера должны
// меняться вместе. Если поменять только одно из них, UI будет показывать
// debug, а журнал продолжит молчать.
func TestLogLevelAppliesAtRuntime(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()

	if err := srv.saveLogSettings(ctx, st, config.LogLevelDebug, true, 0); err != nil {
		t.Fatalf("save log settings: %v", err)
	}
	if got := srv.logLevel(); got != config.LogLevelDebug {
		t.Errorf("logLevel() = %q, ожидалось debug", got)
	}
	if !srv.logHTTPEnabled() {
		t.Error("журнал HTTP-запросов должен быть включён")
	}
	if srv.SlogLevelVar().Level() > slog.LevelDebug {
		t.Error("slog должен пропускать уровень debug после переключения")
	}

	// Возврат к info: debug-сообщения снова отфильтровываются.
	if err := srv.saveLogSettings(ctx, st, config.LogLevelInfo, false, 0); err != nil {
		t.Fatalf("save log settings 2: %v", err)
	}
	if srv.SlogLevelVar().Level() <= slog.LevelDebug {
		t.Error("после возврата к info slog не должен пропускать debug")
	}
	if srv.logHTTPEnabled() {
		t.Error("журнал HTTP-запросов должен быть выключен")
	}
}

// TestLogSettingsPersist — настройки журнала переживают перезапуск:
// новый сервер читает их из БД.
func TestLogSettingsPersist(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()

	if err := srv.saveLogSettings(ctx, st, config.LogLevelDebug, true, 0); err != nil {
		t.Fatalf("save: %v", err)
	}

	// «Перезапуск»: новый сервер с умолчаниями, затем загрузка из БД.
	restarted, err := New(config.Default(), slog.Default())
	if err != nil {
		t.Fatalf("new server 2: %v", err)
	}
	restarted.SetStore(st)
	if err := restarted.LoadLogSettings(ctx); err != nil {
		t.Fatalf("load: %v", err)
	}
	if got := restarted.logLevel(); got != config.LogLevelDebug {
		t.Errorf("после перезапуска уровень = %q, ожидалось debug", got)
	}
	if !restarted.logHTTPEnabled() {
		t.Error("после перезапуска журнал HTTP должен остаться включённым")
	}
}

// TestLogSettingsRejectBadLevel — некорректный уровень в БД не ломает старт:
// действует значение из конфига.
func TestLogSettingsRejectBadLevel(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()

	if err := st.SetSetting(ctx, logLevelKey, "verbose", 0); err != nil {
		t.Fatalf("set setting: %v", err)
	}
	restarted, err := New(config.Default(), slog.Default())
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	restarted.SetStore(st)
	if err := restarted.LoadLogSettings(ctx); err != nil {
		t.Fatalf("load: %v", err)
	}
	if got := restarted.logLevel(); got != config.LogLevelInfo {
		t.Errorf("уровень = %q, ожидалось info (значение в БД невалидно)", got)
	}
	_ = srv
}

// TestScanLoggerForUsesCurrentLevel — сканер получает текущий уровень.
//
// Раньше сканер был жёстко привязан к LevelInfo, поэтому тайминги скана
// нельзя было увидеть, не правя код.
func TestScanLoggerForUsesCurrentLevel(t *testing.T) {
	srv, _ := newTestServer(t)

	srv.applyLogLevel(config.LogLevelInfo)
	if srv.scanLoggerFor().Enabled(logx.LevelDebug) {
		t.Error("при info сканер не должен собирать debug-сообщения")
	}
	srv.applyLogLevel(config.LogLevelDebug)
	if !srv.scanLoggerFor().Enabled(logx.LevelDebug) {
		t.Error("при debug сканер должен собирать debug-сообщения")
	}
}

// TestClearCacheHandler — кнопка сбрасывает кеш и перенаправляет обратно
// в раздел сканирования с результатом.
func TestClearCacheHandler(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()

	// Книга с закешированной аннотацией (как после открытия карточки).
	if _, err := st.ImportBooks(ctx, []store.IngestBook{
		{RelPath: "a", Filename: "a.fb2", Title: "A", Format: "fb2"},
	}); err != nil {
		t.Fatalf("import: %v", err)
	}
	id := onlyBookID(t, st)
	if err := seedAnnotation(ctx, st, id, "старая аннотация"); err != nil {
		t.Fatalf("seed annotation: %v", err)
	}

	tok, sess, csrfC := adminSession(t, srv)
	form := url.Values{csrfFormField: {tok}, "confirm": {"yes"}}
	w := doWithCookies(t, srv, http.MethodPost, "/settings/clear-cache", form, nil, sess, csrfC)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("ожидался редирект 303, получено %d", w.Code)
	}
	loc := w.Header().Get("Location")
	if !strings.Contains(loc, "cache_done=1") || !strings.Contains(loc, "sec=scan") {
		t.Fatalf("Location = %q, ожидались cache_done=1 и sec=scan", loc)
	}

	// Кеш действительно сброшен: у книги снова «не читали».
	b, err := st.GetBook(ctx, id)
	if err != nil {
		t.Fatalf("get book: %v", err)
	}
	if b.Annotation != "" || b.AnnotationLoaded {
		t.Errorf("аннотация не сброшена: ann=%q loaded=%v", b.Annotation, b.AnnotationLoaded)
	}
	// Сама книга на месте.
	if b.Title != "A" {
		t.Errorf("книга пострадала: title=%q", b.Title)
	}
}

// TestClearCacheHandlerRequiresConfirm — без подтверждения ничего не
// сбрасывается: действие всё же меняет данные.
func TestClearCacheHandlerRequiresConfirm(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	if _, err := st.ImportBooks(ctx, []store.IngestBook{
		{RelPath: "a", Filename: "a.fb2", Title: "A", Format: "fb2"},
	}); err != nil {
		t.Fatalf("import: %v", err)
	}
	id := onlyBookID(t, st)
	if err := seedAnnotation(ctx, st, id, "аннотация"); err != nil {
		t.Fatalf("seed annotation: %v", err)
	}

	tok, sess, csrfC := adminSession(t, srv)
	form := url.Values{csrfFormField: {tok}} // без confirm
	w := doWithCookies(t, srv, http.MethodPost, "/settings/clear-cache", form, nil, sess, csrfC)
	if loc := w.Header().Get("Location"); strings.Contains(loc, "cache_done") {
		t.Fatalf("без подтверждения кеш сбрасываться не должен, Location = %q", loc)
	}
	b, err := st.GetBook(ctx, id)
	if err != nil {
		t.Fatalf("get book: %v", err)
	}
	if b.Annotation == "" {
		t.Error("без подтверждения аннотация должна остаться на месте")
	}
}

// onlyBookID возвращает id единственной книги в БД теста.
//
// Методы сохранения аннотации намеренно не входят в интерфейс Store
// (они нужны только хранилищу), поэтому тест работает через SQL.
func onlyBookID(t *testing.T, st store.Store) int64 {
	t.Helper()
	db := st.(*store.DBStore).DB()
	var id int64
	if err := db.QueryRow("SELECT id FROM books ORDER BY id LIMIT 1").Scan(&id); err != nil {
		t.Fatalf("select book id: %v", err)
	}
	return id
}

// seedAnnotation имитирует «карточку книги уже открывали»: аннотация
// записана, флаг прочитанного выставлен.
func seedAnnotation(ctx context.Context, st store.Store, id int64, annotation string) error {
	db := st.(*store.DBStore).DB()
	_, err := db.Exec("UPDATE books SET annotation = ?, annotation_loaded = 1 WHERE id = ?", annotation, id)
	return err
}
