package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const fakeDockerSelfID = "0123456789ab"

// fakeDockerState управляет заглушкой Docker Engine API в тестах OTA.
type fakeDockerState struct {
	composeLabels  map[string]string
	created        chan []byte
	createStatus   int
	startStatus    int
	existingHelper bool
	createCalls    atomic.Int32
	deleteCalls    atomic.Int32
}

// newFakeDockerAPI поднимает заглушку Docker Engine API для проверки OTA:
// version, inspect нашего контейнера, список helper'ов, pull образа helper
// и create/start.
func newFakeDockerAPI(t *testing.T, state *fakeDockerState) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == "/version":
			_, _ = w.Write([]byte(`{"ApiVersion":"1.43"}`))
		case strings.HasSuffix(p, "/containers/json"):
			if state.existingHelper {
				_ = json.NewEncoder(w).Encode([]map[string]any{{
					"Id":    "livehelper0000000000000000000000000000000000000000000000000000",
					"State": "running",
					"Labels": map[string]string{
						"io.eopds.ota": "1",
						"io.eopds.for": fakeDockerSelfID,
					},
				}})
				return
			}
			_, _ = w.Write([]byte(`[]`))
		case strings.HasSuffix(p, "/containers/"+fakeDockerSelfID+"/json"):
			labels := map[string]string{
				"com.docker.compose.project":              "eopds-test",
				"com.docker.compose.service":              "eopds-go",
				"com.docker.compose.project.working_dir":  "/srv/project",
				"com.docker.compose.project.config_files": "/srv/project/docker-compose.hnas.yml",
				"com.docker.compose.image":                "sha256:abcdef",
			}
			for key, value := range state.composeLabels {
				labels["com.docker.compose."+key] = value
			}
			cfg := map[string]any{
				"Id": fakeDockerSelfID,
				"Config": map[string]any{
					"Image":  "ghcr.io/iahtoh/eopds:0.1.15",
					"Env":    []string{"EOPDS_CONFIG_DIR=/config"},
					"Labels": labels,
				},
				"Mounts": []map[string]string{{
					"Type":        "bind",
					"Source":      "/host/config",
					"Destination": configDirInContainer(),
				}},
			}
			_ = json.NewEncoder(w).Encode(cfg)
		case strings.HasSuffix(p, "/json") && strings.Contains(p, "/containers/helper"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Id":    "helper0000000000000000000000000000000000000000000000000000000000",
				"State": map[string]any{"Running": true, "Status": "running"},
			})
		case strings.HasSuffix(p, "/images/create"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"Done"}`))
		case strings.HasSuffix(p, "/containers/create"):
			state.createCalls.Add(1)
			if state.created != nil {
				var body json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("запрос создания helper: %v", err)
				}
				state.created <- body
			}
			if state.createStatus != http.StatusCreated {
				w.WriteHeader(state.createStatus)
				_, _ = w.Write([]byte(`{"message":"create failed"}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"Id":"helper0000000000000000000000000000000000000000000000000000000000"}`))
		case strings.Contains(p, "/start"):
			w.WriteHeader(state.startStatus)
		case r.Method == http.MethodDelete:
			state.deleteCalls.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
}

// fakeDockerAPI поднимает заглушку Docker Engine API для проверки OTA:
// version, inspect нашего контейнера, pull образа helper и create/start.
// createStatus/startStatus — коды ответа на создание и запуск helper'а.
func fakeDockerAPI(t *testing.T, createStatus, startStatus int) *httptest.Server {
	t.Helper()
	return newFakeDockerAPI(t, &fakeDockerState{createStatus: createStatus, startStatus: startStatus})
}

// setupOTATest готовит сервер и окружение для вызова startDockerOTA.
func setupOTATest(t *testing.T, api *httptest.Server) *Server {
	t.Helper()
	srv := newUpdateTestServer(t, 0)
	t.Setenv("EOPDS_CONFIG_DIR", srv.cfg.ConfigDir)
	t.Setenv("EOPDS_SELF_CONTAINER_ID", fakeDockerSelfID)
	t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(api.URL, "http://"))
	return srv
}

// Ошибка создания helper'а не должна навсегда оставлять OTA «занятой»:
// мьютекс освобождается, следующая попытка снова проходит TryLock.
func TestStartDockerOTAReleasesMutexOnCreateError(t *testing.T) {
	api := fakeDockerAPI(t, http.StatusInternalServerError, http.StatusNoContent)
	defer api.Close()
	srv := setupOTATest(t, api)

	env, err := srv.startDockerOTA(t.Context(), false)
	if err == nil {
		t.Fatalf("ожидалась ошибка create, получено окружение %+v", env)
	}
	if !strings.Contains(err.Error(), "create failed") {
		t.Errorf("неожиданная ошибка: %v", err)
	}
	if !srv.otaMu.TryLock() {
		t.Fatal("otaMu остался занят после ошибки create: следующая попытка получит «busy»")
	}
	srv.otaMu.Unlock()

	// Статус-файл: причина неудачи, чтобы плашка не показывала «идёт обновление».
	if st := readOTAStatus(); st.Phase != "failed" || !strings.Contains(st.Message, "create failed") {
		t.Errorf("статус OTA после ошибки create: %+v", st)
	}
}

// Ошибка запуска helper'а тоже освобождает мьютекс.
func TestStartDockerOTAReleasesMutexOnStartError(t *testing.T) {
	api := fakeDockerAPI(t, http.StatusCreated, http.StatusInternalServerError)
	defer api.Close()
	srv := setupOTATest(t, api)

	if _, err := srv.startDockerOTA(t.Context(), false); err == nil {
		t.Fatal("ожидалась ошибка start")
	}
	if !srv.otaMu.TryLock() {
		t.Fatal("otaMu остался занят после ошибки start")
	}
	srv.otaMu.Unlock()
}

// Успешный запуск держит мьютекс, пока идёт операция, и освобождает его,
// когда helper записал итоговый статус.
func TestStartDockerOTAHoldsMutexUntilDone(t *testing.T) {
	api := fakeDockerAPI(t, http.StatusCreated, http.StatusNoContent)
	defer api.Close()
	srv := setupOTATest(t, api)

	if _, err := srv.startDockerOTA(t.Context(), false); err != nil {
		t.Fatalf("startDockerOTA: %v", err)
	}
	if srv.otaMu.TryLock() {
		srv.otaMu.Unlock()
		t.Fatal("мьютекс свободен, пока операция ещё идёт")
	}

	// Helper завершился: статус done, watchOTA должен снять блокировку.
	if err := writeOTAStatus("done", ""); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(6 * time.Second)
	for {
		if srv.otaMu.TryLock() {
			srv.otaMu.Unlock()
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("мьютекс не освободился после статуса done")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Причина неудачи пишется в общий каталог конфигурации и переживает
// отсутствие доступа к файлу статуса (ошибка записи не маскирует причину).
func TestOTAFailedReasonSurvivesLock(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("EOPDS_CONFIG_DIR", dir)
	if err := writeOTAStatus("failed", "compose up failed (rc=1)"); err != nil {
		t.Fatal(err)
	}
	st := readOTAStatus()
	if st.Phase != "failed" || st.Message != "compose up failed (rc=1)" {
		t.Fatalf("статус: %+v", st)
	}
	if info, err := os.Stat(dir + "/.ota-status"); err != nil || info.Size() == 0 {
		t.Fatalf("файл статуса: %v", err)
	}
}

// panic в watcher не должен навсегда оставлять otaMu занятым: recover пишет
// failed-статус, а defer освобождает мьютекс.
type panicRoundTripper struct{}

func (panicRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	panic("roundtrip panic")
}

func TestWatchOTAReleasesMutexOnPanic(t *testing.T) {
	srv := newUpdateTestServer(t, 0)
	t.Setenv("EOPDS_CONFIG_DIR", srv.cfg.ConfigDir)
	old := otaWatchInterval
	otaWatchInterval = time.Millisecond
	defer func() { otaWatchInterval = old }()

	if err := writeOTAStatus("failed", "init"); err != nil {
		t.Fatal(err)
	}
	c := &dockerClient{
		client: &http.Client{Transport: panicRoundTripper{}},
		host:   "http://docker",
		apiVer: "1.43",
	}
	srv.otaMu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.watchOTA(c, "helper1", nil)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("watchOTA не завершился после паники")
	}
	if !srv.otaMu.TryLock() {
		t.Fatal("otaMu остался занят после паники в watchOTA")
	}
	srv.otaMu.Unlock()
	if st := readOTAStatus(); st.Phase != "failed" || !strings.Contains(st.Message, "внутренняя ошибка OTA") {
		t.Fatalf("после паники ожидался failed-статус, получен %+v", st)
	}
}

// watchOTA сообщает реальный итог операции (failed/done) в callback
// автообновления, а не только факт запуска helper'а.
func TestWatchOTAReportsFinalOutcome(t *testing.T) {
	api := fakeDockerAPI(t, http.StatusCreated, http.StatusNoContent)
	defer api.Close()
	srv := setupOTATest(t, api)
	old := otaWatchInterval
	otaWatchInterval = 10 * time.Millisecond
	defer func() { otaWatchInterval = old }()

	type outcome struct{ phase, message string }
	calls := make(chan outcome, 1)
	if _, err := srv.startDockerOTAWithResult(t.Context(), false, func(phase, message string) {
		calls <- outcome{phase, message}
	}); err != nil {
		t.Fatalf("startDockerOTAWithResult: %v", err)
	}
	if err := writeOTAStatus("failed", "compose up failed (rc=1)"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-calls:
		if got.phase != "failed" || !strings.Contains(got.message, "compose up failed") {
			t.Fatalf("callback получил %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("callback не получил результат OTA")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if srv.otaMu.TryLock() {
			srv.otaMu.Unlock()
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("otaMu не освободился после результата OTA")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Перезапуск приложения во время pull: helper предыдущей операции жив,
// поэтому ResetStaleOTAStatus не удаляет активный статус.
func TestResetStaleOTAStatusKeepsStatusWhileHelperAlive(t *testing.T) {
	api := newFakeDockerAPI(t, &fakeDockerState{existingHelper: true})
	defer api.Close()
	dir := t.TempDir()
	t.Setenv("EOPDS_CONFIG_DIR", dir)
	t.Setenv("EOPDS_SELF_CONTAINER_ID", fakeDockerSelfID)
	t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(api.URL, "http://"))
	statusFile, _ := otaLocalPaths()
	if err := os.WriteFile(statusFile, []byte("pulling\nprevious-process\n\nold-op\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ResetStaleOTAStatus(); err != nil {
		t.Fatalf("ResetStaleOTAStatus: %v", err)
	}
	st := readOTAStatus()
	if st.Phase != "pulling" || st.Origin != "previous-process" || st.OperationID != "old-op" {
		t.Fatalf("активный статус живого helper'а изменён: %+v", st)
	}
}

// При живом helper'е предыдущей операции новый запуск OTA отклоняется
// ErrDockerRunning, а статус не перезаписывается на starting.
func TestStartDockerOTABlockedByLiveHelper(t *testing.T) {
	state := &fakeDockerState{
		createStatus:   http.StatusCreated,
		startStatus:    http.StatusNoContent,
		existingHelper: true,
	}
	api := newFakeDockerAPI(t, state)
	defer api.Close()
	srv := setupOTATest(t, api)
	statusFile, _ := otaLocalPaths()
	if err := os.WriteFile(statusFile, []byte("prepared\nprevious-process\n\nold-op\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.startDockerOTA(t.Context(), false); !errors.Is(err, ErrDockerRunning) {
		t.Fatalf("ожидалась ErrDockerRunning, получено %v", err)
	}
	if got := state.createCalls.Load(); got != 0 {
		t.Fatalf("helper создан при живом предыдущем helper'е: createCalls=%d", got)
	}
	st := readOTAStatus()
	if st.Phase != "prepared" || st.Origin != "previous-process" || st.OperationID != "old-op" {
		t.Fatalf("статус живой операции перезаписан: %+v", st)
	}
	if !srv.otaMu.TryLock() {
		t.Fatal("otaMu остался занят после ErrDockerRunning")
	}
	srv.otaMu.Unlock()
}

// watcher не принимает done/failed с чужим Origin/id операции, не удаляет
// свой helper и не освобождает мьютекс до собственного итогового статуса.
func TestWatchOTAIgnoresForeignOrigin(t *testing.T) {
	api := fakeDockerAPI(t, http.StatusCreated, http.StatusNoContent)
	defer api.Close()
	srv := setupOTATest(t, api)
	old := otaWatchInterval
	otaWatchInterval = 10 * time.Millisecond
	defer func() { otaWatchInterval = old }()

	type outcome struct{ phase, message string }
	calls := make(chan outcome, 1)
	env, err := srv.startDockerOTAWithResult(t.Context(), false, func(phase, message string) {
		calls <- outcome{phase, message}
	})
	if err != nil {
		t.Fatalf("startDockerOTAWithResult: %v", err)
	}
	statusFile, _ := otaLocalPaths()
	if err := os.WriteFile(statusFile, []byte("failed\nforeign-process\nforeign failure\nforeign-op\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-calls:
		t.Fatalf("watcher принял чужой статус: %+v", got)
	case <-time.After(150 * time.Millisecond):
	}
	if srv.otaMu.TryLock() {
		srv.otaMu.Unlock()
		t.Fatal("otaMu освобождён по чужому статусу")
	}
	if err := writeOTAStatusFor(env.OperationID, "done", ""); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-calls:
		if got.phase != "done" {
			t.Fatalf("callback получил %+v, ожидался done", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watcher не принял собственный статус done")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if srv.otaMu.TryLock() {
			srv.otaMu.Unlock()
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("otaMu не освободился после собственного done")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
