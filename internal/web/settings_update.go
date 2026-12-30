package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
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
//   - InContainer без OTA — показываем причину и ссылку на настройку;
//   - CanSelfUpdate=true — доступна кнопка «Обновить» (подмена + перезапуск);
//   - иначе (не в контейнере, но бинарник недоступен для записи) — просим
//     обновиться вручную (скачать релиз).
func (s *Server) updateData(r *http.Request, data map[string]any) {
	ota := readOTAStatus()
	flash := r.URL.Query().Get("upd")

	st, enabled := s.UpdateStatus()
	data["UpdEnabled"] = enabled
	data["UpdStatus"] = st
	data["CurrentVersion"] = version.String()
	data["UpdInstance"] = instanceID
	data["UpdVersion"] = version.Version
	// A redirect can land on the replacement process if it starts quickly.
	// Wait only when this process is the one that accepted the update.
	origin := r.URL.Query().Get("from")
	if origin == "" {
		origin = instanceID
	}
	if flash == "applied" && origin != instanceID && r.URL.Query().Get("previous") == version.Version {
		flash = "unchanged"
	}
	watching := (flash == "applied" && origin == instanceID) ||
		(ota.active() && ota.Origin == instanceID)
	if watching {
		data["UpdWaitOrigin"] = instanceID
	}
	data["UpdInterval"] = s.cfg.UpdateCheckInterval.String()
	data["UpdPrerelease"] = s.cfg.UpdatePrerelease
	// Обновление контейнера через Docker (helper пересоздаёт контейнер).
	issue := dockerOTAIssue()
	data["UpdDockerIssue"] = issue
	data["UpdDockerOTA"] = issue == ""
	// Автообновление: сама настройка и признак того, что в этом окружении
	// её есть чем применить (Docker OTA или подмена бинарника). В контейнере
	// без docker-сокета переключатель не показываем: он ничего не изменит.
	data["UpdAuto"] = s.autoUpdateEnabled()
	data["UpdCanApply"] = (st.InContainer && issue == "") || st.CanSelfUpdate
	data["UpdOTA"] = ota
	// Панель «Что нового»: несколько последних версий (кэш апдейтера).
	data["UpdChangelog"] = changelogEntries(st)
	if st.LastCheckedAt.IsZero() {
		data["UpdCheckedAt"] = ""
	} else {
		data["UpdCheckedAt"] = st.LastCheckedAt.Local().Format("02.01.2006 15:04:05")
	}
	// Код результата предыдущего действия (?upd=…) — для плашки.
	if flash != "" && !(flash == "applied" && watching) {
		data["UpdFlash"] = flash
	}
	// Успешное действие: прошлая неудача больше не актуальна.
	if flash == "applied" || flash == "latest" || flash == "found" {
		_ = storeOTAAttemptDetail("")
	}
	// Причина последней неудачи OTA (текст плашки для неуспешных кодов).
	attempt := readOTAAttemptDetail()
	// «failed» от прошлого запуска процесса показываем спокойной строкой
	// «прошлая попытка», не записывая файлы из GET-обработчика. Успешное
	// действие сбрасывает пометку.
	if ota.Phase == "failed" && flash == "" && strings.TrimSpace(ota.Message) != "" {
		if strings.TrimSpace(attempt) == "" {
			attempt = strings.TrimSpace(ota.Message)
		}
	}
	if flash == "" || flash == "applied" || flash == "latest" || flash == "found" {
		data["UpdOTAAttempt"] = attempt
	}
	// Текст плашки для неуспешных кодов: подставляем подробную причину,
	// а не общий «Не удалось проверить или применить обновление».
	tr := s.i18n.Translator(resolveLang(r))
	switch flash {
	case "failed":
		if attempt != "" {
			data["UpdFlashDetail"] = printfMsg(tr("upd.ota_failed"), attempt)
		}
	case "no_socket":
		if attempt != "" {
			data["UpdFlashDetail"] = printfMsg(tr("upd.no_socket_detail"), attempt)
		}
	case "local_image":
		data["UpdFlashDetail"] = tr("upd.flash.local_image")
	}
}

func printfMsg(format, arg string) string {
	return printfMsgAny(format, arg)
}

// printfMsgAny подставляет любое число аргументов в строку перевода.
//
// Первый аргумент — сам шаблон (уже переведённый). Заполнители %s
// заменяются по порядку; если их меньше, чем аргументов, остаток
// дописывается через запятую — лучше показать данные лишний раз, чем
// потерять их молча.
func printfMsgAny(format string, args ...any) string {
	out := format
	used := 0
	for _, a := range args {
		if !strings.Contains(out, "%s") {
			break
		}
		out = strings.Replace(out, "%s", fmt.Sprint(a), 1)
		used++
	}
	if used == 0 {
		// Шаблон без заполнителей, но данные есть: не теряем их.
		if len(args) > 0 && !strings.Contains(format, "%s") {
			parts := make([]string, 0, len(args))
			for _, a := range args {
				parts = append(parts, fmt.Sprint(a))
			}
			return format + ": " + strings.Join(parts, ", ")
		}
		return format
	}
	return out
}

// otaAttemptDetailPath — файл с подробной причиной последней неудачи OTA
// (рядом с файлами статуса в каталоге конфигурации).
func otaAttemptDetailPath() string {
	statusFile, _ := otaLocalPaths()
	return strings.TrimSuffix(statusFile, "/.ota-status") + "/.ota-attempt"
}

// storeOTAAttemptDetail сохраняет причину неудачи (пустая строка — сброс).
// Файл содержит внутренние пути/ошибки Docker, поэтому создаётся атомарно
// с правами 0600 (как и файлы статуса/журнала helper'а).
func storeOTAAttemptDetail(msg string) error {
	p := otaAttemptDetailPath()
	if strings.TrimSpace(msg) == "" {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".ota-attempt-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	_, writeErr := f.WriteString(msg + "\n")
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func readOTAAttemptDetail() string {
	b, err := os.ReadFile(otaAttemptDetailPath())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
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
			// Причина подробно (в т.ч. «No such image: …»), сама плашка
			// покажет её вместо общего текста «Не удалось проверить…».
			_ = storeOTAAttemptDetail(err.Error())
			http.Redirect(w, r, back+otaErrorCode(err)+"#version", http.StatusSeeOther)
			return
		}
		// Успешный запуск: прошлая неудача больше не актуальна.
		_ = storeOTAAttemptDetail("")
		// Helper запущен: страница опрашивает /api/admin/update и ждёт
		// перезапуска сервиса (см. шаблон settings_updates).
		http.Redirect(w, r, back+"applied&from="+instanceID+"&previous="+url.QueryEscape(version.Version)+"#upd-restart", http.StatusSeeOther)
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
	http.Redirect(w, r, back+"applied&from="+instanceID+"#upd-restart", http.StatusSeeOther)
}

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
