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

// updateData наполняет шаблон раздела «Настройки → Обновления».
//
// Логика отображения:
//   - Enabled=false — самообновление выключено (EOPDS_UPDATE_CHECK_INTERVAL=0);
//   - InContainer + DockerOTA — доступно обновление через Docker (helper
//     пересоздаёт контейнер на новом образе);
//   - InContainer без OTA — подменить бинарник нельзя, показываем подсказку
//     `docker compose pull && docker compose up -d`;
//   - CanSelfUpdate=true — доступна кнопка «Обновить» (подмена + перезапуск);
//   - иначе (не в контейнере, но бинарник недоступен для записи) — просим
//     обновиться вручную (скачать релиз).
func (s *Server) updateData(r *http.Request, data map[string]any) {
	st, enabled := s.UpdateStatus()
	data["UpdEnabled"] = enabled
	data["UpdStatus"] = st
	data["CurrentVersion"] = version.String()
	// Короткий git-хеш — сведения о сборке (у образов из Dockerfile может
	// быть «unknown», поэтому маркером свежести процесса служит instance).
	data["CurrentCommit"] = version.Commit
	// Уникальный id текущего процесса: страница обновления ждёт его смены
	// после пересоздания контейнера (см. settings.html, блок «upd-restart»).
	data["CurrentInstance"] = instanceID
	data["UpdInterval"] = s.cfg.UpdateCheckInterval.String()
	data["UpdPrerelease"] = s.cfg.UpdatePrerelease
	// Обновление контейнера через Docker (helper пересоздаёт контейнер).
	data["UpdDockerOTA"] = s.dockerOTAEnabled()
	data["UpdOTA"] = readOTAStatus()
	// Панель «Что нового»: несколько последних версий (кэш апдейтера).
	data["UpdChangelog"] = changelogEntries(st)
	if st.LastCheckedAt.IsZero() {
		data["UpdCheckedAt"] = ""
	} else {
		data["UpdCheckedAt"] = st.LastCheckedAt.Local().Format("02.01.2006 15:04:05")
	}
	// Код результата предыдущего действия (?upd=…) — для плашки.
	if f := r.URL.Query().Get("upd"); f != "" {
		data["UpdFlash"] = f
	}
}

// handleUpdatePageCheck — POST /settings/update/check: кнопка «Проверить»
// в разделе настроек. В отличие от API-эндпоинта возвращает редирект с
// кодом результата (?upd=), чтобы страница показала плашку.
func (s *Server) handleUpdatePageCheck(w http.ResponseWriter, r *http.Request) {
	back := "/settings?sec=updates&lang=" + resolveLang(r) + "&upd="
	upd := s.getUpdater()
	if upd == nil {
		http.Redirect(w, r, back+"disabled", http.StatusSeeOther)
		return
	}
	// Ограничиваем проверку разумным таймаутом (как API-хендлер апдейтера).
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	st, err := upd.CheckNow(ctx)
	switch {
	case err != nil:
		http.Redirect(w, r, back+updateErrorCode(err)+"#version", http.StatusSeeOther)
	case st.UpdateAvailable:
		http.Redirect(w, r, back+"found#version", http.StatusSeeOther)
	default:
		http.Redirect(w, r, back+"latest#version", http.StatusSeeOther)
	}
}

// handleUpdatePageApply — POST /settings/update/apply: кнопка «Обновить».
// При успехе процесс перезапустится (страница перезагрузится сама),
// при ошибке — редирект с кодом результата.
//
// В контейнере, если доступна Docker OTA (Docker-сокет смонтирован),
// вместо подмены бинарника запускается helper-контейнер, который делает
// `docker compose pull` + `up -d` и пересоздаёт наш контейнер на новом образе.
func (s *Server) handleUpdatePageApply(w http.ResponseWriter, r *http.Request) {
	back := "/settings?sec=updates&lang=" + resolveLang(r) + "&upd="
	if updateInContainer() && s.dockerOTAEnabled() {
		// В контейнере подменить бинарник нельзя — пересоздаём контейнер.
		if _, err := s.startDockerOTA(r.Context(), true); err != nil {
			s.log.Warn("OTA: запуск", "err", err)
			http.Redirect(w, r, back+otaErrorCode(err)+"#version", http.StatusSeeOther)
			return
		}
		// Helper запущен: страница опрашивает /api/admin/update и ждёт
		// перезапуска сервиса (см. шаблон settings_updates).
		http.Redirect(w, r, back+"applied#version", http.StatusSeeOther)
		return
	}
	upd := s.getUpdater()
	if upd == nil {
		http.Redirect(w, r, back+"disabled", http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	if err := upd.Apply(ctx); err != nil {
		s.log.Warn("самообновление: применение", "err", err)
		http.Redirect(w, r, back+updateErrorCode(err)+"#version", http.StatusSeeOther)
		return
	}
	s.logEvent(r.Context(), store.EventInfo, eventUpdateApplied,
		map[string]string{"version": upd.Status().LatestVersion})
	// Бинарник подменён; перезапуск произойдёт через ~0.5 с. Отдаём страницу,
	// которая дождётся подъёма сервиса (см. шаблон settings_updates).
	http.Redirect(w, r, back+"applied#version", http.StatusSeeOther)
}

// otaErrorCode переводит ошибку запуска Docker OTA в машинный код для UI.
func otaErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrDockerRunning):
		return "busy"
	case errors.Is(err, ErrLocalImage):
		return "local_image"
	case errors.Is(err, ErrDockerUnavailable):
		return "no_socket"
	default:
		return "failed"
	}
}

// changelogEntry — один релиз в панели «Что нового».
type changelogEntry struct {
	Version    string // версия без префикса «v»
	URL        string // страница релиза на GitHub
	Date       string // дата публикации (локальная)
	Notes      string // changelog без футера GoReleaser
	Prerelease bool
}

// changelogEntries собирает список релизов для панели «Что нового». Если
// список ещё не загружен (апдейтер только поднялся), отдаём одну запись с
// changelog последнего релиза, чтобы кнопка не пропадала.
func changelogEntries(st selfupdater.Status) []changelogEntry {
	var out []changelogEntry
	for _, rel := range st.RecentReleases {
		entry := changelogEntry{
			Version:    rel.Version,
			URL:        rel.URL,
			Notes:      rel.Notes,
			Prerelease: rel.Prerelease,
		}
		if !rel.PublishedAt.IsZero() {
			entry.Date = rel.PublishedAt.Local().Format("02.01.2006")
		}
		out = append(out, entry)
	}
	if len(out) == 0 && st.Changelog != "" {
		out = append(out, changelogEntry{
			Version: st.LatestVersion,
			URL:     st.ReleaseURL,
			Notes:   st.Changelog,
		})
	}
	return out
}

// handleUpdatePage — GET /settings/update: перенаправляет на раздел настроек
// «Обновления» (канонический адрес — /settings?sec=updates).
func (s *Server) handleUpdatePage(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/settings?sec=updates&lang="+resolveLang(r), http.StatusSeeOther)
}
