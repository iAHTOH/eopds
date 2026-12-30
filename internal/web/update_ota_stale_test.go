package web

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/platform/config"
)

// Зависшие активные статусы OTA от прошлого процесса сбрасываются при
// старте, а завершённая ошибка (failed) сохраняется для истории попытки.
func TestResetStaleOTAStatus(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("EOPDS_CONFIG_DIR", dir)
	for _, phase := range []string{"helper", "starting", "pulling", "prepared"} {
		if err := writeOTAStatus(phase, ""); err != nil {
			t.Fatalf("writeOTAStatus(%s): %v", phase, err)
		}
		if st := readOTAStatus(); !st.active() {
			t.Fatalf("статус %s должен быть активным: %+v", phase, st)
		}
		if err := ResetStaleOTAStatus(); err != nil {
			t.Fatalf("ResetStaleOTAStatus(%s): %v", phase, err)
		}
		if st := readOTAStatus(); st.Phase != "idle" {
			t.Fatalf("статус %s не сброшен: %+v", phase, st)
		}
	}

	if err := writeOTAStatus("failed", "compose up failed"); err != nil {
		t.Fatal(err)
	}
	if err := ResetStaleOTAStatus(); err != nil {
		t.Fatal(err)
	}
	if st := readOTAStatus(); st.Phase != "failed" || st.Message != "compose up failed" {
		t.Fatalf("failed-статус не должен сбрасываться при старте: %+v", st)
	}
}

// Отсутствие файла статуса — idle, а ошибка доступа к существующему файлу
// не должна маскироваться под idle.
func TestReadOTAStatusDistinguishesMissingAndPermission(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("EOPDS_CONFIG_DIR", dir)
	if st := readOTAStatus(); st.Phase != "idle" || st.readErr != nil {
		t.Fatalf("без файла статуса ожидался idle: %+v", st)
	}
	if os.Geteuid() == 0 {
		t.Skip("root читает файл с правами 000")
	}
	statusFile, _ := otaLocalPaths()
	if err := os.WriteFile(statusFile, []byte("pulling\norigin\n\nop\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(statusFile, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(statusFile, 0o600)
	st := readOTAStatus()
	if st.Phase == "idle" || st.readErr == nil {
		t.Fatalf("ошибка доступа замаскирована под idle: %+v", st)
	}
}

// Ошибка незавершённого OTA из прошлого запуска не должна появляться в новой сессии процесса.
func TestUpdatePageOTAStaleFailureNotShown(t *testing.T) {
	srv := newUpdateTestServer(t, config.DefaultUpdateCheckInterval)
	// Файлы OTA читаются из configDirInContainer(); направляем их в tmp.
	t.Setenv("EOPDS_CONFIG_DIR", srv.cfg.ConfigDir)

	// Хвост неудачной попытки прошлого процесса.
	writeOTAStatus("failed", "docker create: status 404: No such image: docker:cli")

	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	w := do(t, srv, http.MethodGet, "/settings?sec=updates", nil, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("ожидался 200, получен %d", w.Code)
	}
	body := w.Body.String()
	if strings.Contains(body, "No such image: docker:cli\n") {
		t.Errorf("страница показывает ошибку прошлого запуска процесса:\n%s", body)
	}
	// Вместо плашки с текущей ошибкой — спокойная строка «прошлая попытка».
	// Язык по умолчанию в тесте — английский.
	if !strings.Contains(body, "The previous attempt to update the container failed") {
		t.Errorf("нет строки «прошлая попытка» в теле страницы")
	}
	// Повторный рендер не должен тащить status=failed дальше: запись в файл
	// могла не удаться (чужой владелец), но плашка «ошибка сейчас» не нужна.
	if strings.Contains(body, "alert\" role=\"alert\"") {
		t.Errorf("ошибка показана как текущая")
	}
}

func TestUpdatePageFlashFailedShowsReason(t *testing.T) {
	srv := newUpdateTestServer(t, config.DefaultUpdateCheckInterval)
	t.Setenv("EOPDS_CONFIG_DIR", srv.cfg.ConfigDir)
	if err := storeOTAAttemptDetail("docker create: status 404: No such image: docker:cli"); err != nil {
		t.Fatalf("storeOTAAttemptDetail: %v", err)
	}

	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	w := do(t, srv, http.MethodGet, "/settings?sec=updates&upd=failed", nil, hdr)
	body := w.Body.String()
	if !strings.Contains(body, "docker create: status 404: No such image: docker:cli") {
		t.Errorf("нет плашки с причиной неудачи")
	}
	if !strings.Contains(body, "Container update failed") {
		t.Errorf("нет префикса «Container update failed»")
	}
}

func TestUpdatePageAppliedClearsAttempt(t *testing.T) {
	srv := newUpdateTestServer(t, config.DefaultUpdateCheckInterval)
	t.Setenv("EOPDS_CONFIG_DIR", srv.cfg.ConfigDir)
	writeOTAStatus("failed", "прошлая ошибка")
	_ = storeOTAAttemptDetail("прошлая ошибка")

	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	w := do(t, srv, http.MethodGet, "/settings?sec=updates&upd=applied", nil, hdr)
	body := w.Body.String()
	if strings.Contains(body, "прошлая ошибка") {
		t.Errorf("старая ошибка показана после успешного применения")
	}
	if got := readOTAAttemptDetail(); got != "" {
		t.Errorf("причина не сброшена: %q", got)
	}
}
