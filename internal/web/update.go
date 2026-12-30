package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	selfupdater "github.com/iAHTOH/go-selfupdater"

	"github.com/iAHTOH/eopds/internal/platform/version"
	"github.com/iAHTOH/eopds/internal/store"
)

// Константы самообновления: репозиторий релизов eopds и префикс ассетов
// (файлы вида eopds_<версия>_<os>_<arch>.tar.gz, см. .goreleaser.yaml).
const (
	updateRepoOwner   = "iAHTOH"
	updateRepoName    = "eopds"
	updateAssetPrefix = "eopds"
)

// Категории событий журнала системы для самообновления (переводы ev.update.*).
const (
	eventUpdateAvailable = "update.available"
	eventUpdateApplied   = "update.applied"
)

// initUpdater создаёт апдейтер при построении сервера. Ошибка инициализации
// (например, не удалось определить путь к исполняемому файлу) не фатальна:
// сервер поднимется без самообновления, раздел «Обновления» сообщит об этом.
func (s *Server) initUpdater() {
	cfg := s.cfg
	if !cfg.UpdatesEnabled() {
		// Проверки выключены администратором (EOPDS_UPDATE_CHECK_INTERVAL=0):
		// ручные проверка и обновление тоже недоступны (409).
		s.log.Info("самообновление выключено", "причина", "EOPDS_UPDATE_CHECK_INTERVAL=0")
		return
	}
	upd, err := selfupdater.New(selfupdater.Config{
		CurrentVersion:  version.Version,
		RepoOwner:       updateRepoOwner,
		RepoName:        updateRepoName,
		AssetPrefix:     updateAssetPrefix,
		CheckInterval:   cfg.UpdateCheckInterval,
		AllowPreRelease: cfg.UpdatePrerelease,
		GitHubToken:     cfg.GitHubToken,
		HTTPClient:      &http.Client{Timeout: 2 * time.Minute},
		Hooks: selfupdater.Hooks{
			// Новая версия найдена (фоновой проверкой или вручную) — пишем
			// событие в журнал системы. Хук может вызываться из горутины,
			// поэтому берём собственный контекст.
			OnUpdateAvailable: func(st selfupdater.Status) {
				s.logEvent(context.Background(), store.EventInfo, eventUpdateAvailable,
					map[string]string{"version": st.LatestVersion})
			},
			// Перед подменой процесса: закрываем БД и освобождаем ресурсы.
			BeforeRestart: s.beforeRestart,
		},
		Logger: s.log,
	})
	if err != nil {
		s.log.Warn("самообновление недоступно", "err", err)
		return
	}
	s.mu.Lock()
	s.updater = upd
	s.mu.Unlock()
}

func (s *Server) getUpdater() *selfupdater.Updater {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.updater
}

// StartUpdater запускает фоновую проверку обновлений до отмены ctx.
// Возвращает false, если самообновление недоступно.
func (s *Server) StartUpdater(ctx context.Context) bool {
	upd := s.getUpdater()
	if upd == nil {
		return false
	}
	upd.Start(ctx)
	s.log.Info("фоновая проверка обновлений запущена",
		"интервал", s.cfg.UpdateCheckInterval.String())
	return true
}

// UpdateStatus возвращает текущее состояние апдейтера (для шаблонов).
// ok=false, если самообновление недоступно в этом окружении.
func (s *Server) UpdateStatus() (selfupdater.Status, bool) {
	upd := s.getUpdater()
	if upd == nil {
		return selfupdater.Status{CurrentVersion: version.Version}, false
	}
	return upd.Status(), true
}

// beforeRestart — хук перед перезапуском процесса после подмены бинарника.
// Останавливает фоновое обслуживание и закрывает соединения с БД. Ошибки не
// возвращаем: бинарник уже заменён, и блокировать перезапуск из-за закрытия
// ресурсов не нужно (процесс всё равно завершится через exec(2)).
func (s *Server) beforeRestart() error {
	s.log.Info("подготовка к перезапуску после обновления")
	s.StopMaintenance()
	s.StopTelegram()
	s.StopWhatsApp()
	if st := s.getStore(); st != nil {
		if err := st.Close(); err != nil {
			s.log.Warn("закрытие БД перед перезапуском", "err", err)
		}
	}
	return nil
}

func updateErrorCode(err error) string {
	switch {
	case errors.Is(err, selfupdater.ErrInContainer):
		return "in_container"
	case errors.Is(err, selfupdater.ErrNotWritable):
		return "not_writable"
	case errors.Is(err, selfupdater.ErrNoUpdate):
		return "no_update"
	case errors.Is(err, selfupdater.ErrUpdateInProgress):
		return "busy"
	default:
		return "failed"
	}
}

// handleUpdateStatus — GET /api/admin/update: состояние апдейтера.
//
// В контейнере с доступным Docker-сокетом (OTA) отдаём расширенный ответ:
// статус обновления, признак OTA и текущую фазу операции (для опроса
// страницей после запуска helper'а).
func (s *Server) handleUpdateStatus(w http.ResponseWriter, r *http.Request) {
	ota := s.dockerOTAEnabled()
	if upd := s.getUpdater(); upd != nil {
		st := upd.Status()
		if ota {
			writeJSON(w, http.StatusOK, updateStatusWithOTA(st, true))
			return
		}
		writeJSON(w, http.StatusOK, st)
		return
	}
	resp := map[string]any{
		"current_version": version.Version,
		"enabled":         false,
		"can_self_update": false,
		"in_container":    updateInContainer(),
	}
	if ota {
		resp["can_self_update"] = true
		resp["update_mode"] = "docker"
		resp["ota"] = readOTAStatusWithProgress()
	}
	writeJSON(w, http.StatusOK, resp)
}

// updateStatusWithOTA расширяет статус апдейтера полями Docker OTA.
func updateStatusWithOTA(st selfupdater.Status, ota bool) map[string]any {
	resp := map[string]any{
		"current_version":  st.CurrentVersion,
		"latest_version":   st.LatestVersion,
		"update_available": st.UpdateAvailable,
		"in_container":     st.InContainer,
		"can_self_update":  st.CanSelfUpdate || ota,
		"release_url":      st.ReleaseURL,
		"release_notes":    st.ReleaseNotes,
		"changelog":        st.Changelog,
		"recent_releases":  st.RecentReleases,
		"last_checked_at":  st.LastCheckedAt,
		"last_error":       st.LastError,
	}
	if ota {
		resp["update_mode"] = "docker"
		resp["ota"] = readOTAStatusWithProgress()
	} else if st.InContainer {
		resp["update_mode"] = "container"
	}
	return resp
}

// handleUpdateCheck — POST /api/admin/update/check: принудительная проверка.
// Ответ формирует сам апдейтер (200 со статусом либо 409/502 с ошибкой).
func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	upd := s.getUpdater()
	if upd == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "updates_disabled"})
		return
	}
	upd.CheckHandler()(w, r)
}

// handleUpdateApply — POST /api/admin/update/apply: скачать и применить
// обновление. В контейнере с Docker OTA — пересоздание контейнера через
// helper; иначе — подмена бинарника библиотекой. Успешное применение
// дополнительно фиксируем в журнале системы.
func (s *Server) handleUpdateApply(w http.ResponseWriter, r *http.Request) {
	if updateInContainer() && s.dockerOTAEnabled() {
		if _, err := s.startDockerOTA(r.Context(), true); err != nil {
			s.log.Warn("OTA: запуск", "err", err)
			code := http.StatusInternalServerError
			switch {
			case errors.Is(err, ErrDockerRunning):
				code = http.StatusConflict
			case errors.Is(err, ErrLocalImage), errors.Is(err, ErrDockerUnavailable):
				code = http.StatusBadRequest
			}
			tr := s.translatorFor(r)
			reason := otaErrorCode(err)
			message := tr("upd.flash." + reason)
			if reason == "failed" || reason == "no_socket" {
				message += " " + err.Error()
				_ = storeOTAAttemptDetail(err.Error())
			}
			writeJSON(w, code, map[string]string{"error": reason, "message": message})
			return
		}
		_ = storeOTAAttemptDetail("")
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "restarting", "mode": "docker"})
		return
	}
	upd := s.getUpdater()
	if upd == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "updates_disabled"})
		return
	}
	version := upd.Status().LatestVersion
	rec := &statusRecorder{ResponseWriter: w}
	upd.ApplyHandler()(rec, r)
	if rec.status == http.StatusAccepted {
		s.logEvent(r.Context(), store.EventInfo, eventUpdateApplied,
			map[string]string{"version": version})
	}
}

// statusRecorder запоминает HTTP-код ответа (для фиксации успеха в журнале).
type statusRecorder struct {
	http.ResponseWriter
	status int
}

// WriteHeader запоминает код и передаёт его дальше.
func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

// Write гарантирует, что статус 200 будет зафиксирован при первом Write.
func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}
