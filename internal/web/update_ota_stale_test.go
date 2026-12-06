package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/platform/config"
)

// TestUpdatePageOTAStaleFailureNotShown: незавершённая попытка OTA из
// прошлого запуска процесса (например, «No such image: docker:cli» от
// СТАРОГО бинарника) не должна висеть на странице обновлений.
//
// Воспроизведение бага: файл статуса «failed» на диске, повторный запуск
// контейнера с исправленным кодом — страница открывается, и пользователь
// видит старую ошибку, будто она произошла только что.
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

// TestUpdatePageFlashFailedShowsReason: свежая неудача (?upd=failed)
// показывает конкретную причину, а не общий текст.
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

// TestUpdatePageAppliedClearsAttempt: успешное применение (?upd=applied)
// сбрасывает прошлую причину и гасит «failed» — старая ошибка не видна.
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
