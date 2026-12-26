package web

// Автообновление (раздел «Настройки → Обновления»).
//
// Администратор включает автообновление, и приложение само ставит новые
// релизы в ночном окне (03:00–05:00 по локальному времени контейнера).
//
// Условия:
//   - настройка живёт в БД (ключ update.auto) и переживает пересоздание
//     контейнера;
//   - применять умеем только там, где есть путь обновления: Docker OTA
//     (контейнер с docker-сокетом) или подмена бинарника;
//   - версия, на которой попытка уже падала, повторно не ставится, иначе
//     каждую ночь запускалась бы одна и та же неудачная попытка;
//   - в окне релиз проверяется не чаще раза в час: анонимный GitHub API
//     отдаёт 60 запросов в час на IP, а фоновая проверка апдейтера и так
//     ходит туда со своим интервалом (EOPDS_UPDATE_CHECK_INTERVAL).

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/iAHTOH/eopds/internal/store"
)

const (
	// autoUpdateKey — настройка «Автообновление» (true/false).
	autoUpdateKey = "update.auto"
	// autoUpdateFailedKey — версия, на которой автообновление уже падало.
	autoUpdateFailedKey = "update.auto_failed"

	// Окно автоустановки (часы локального времени): ночь, минимум читателей.
	autoUpdateWindowStart = 3
	autoUpdateWindowEnd   = 5

	// autoUpdatePollInterval — как часто просыпается фоновый цикл;
	// сам он в сеть не ходит, пока не наступит окно и не придёт время проверки.
	autoUpdatePollInterval = time.Minute
	// autoUpdateRecheckInterval — минимальный интервал между проверками
	// релиза внутри окна.
	autoUpdateRecheckInterval = time.Hour
)

// autoUpdateState — состояние автообновления (настройка + неудачная версия).
type autoUpdateState struct {
	mu     sync.RWMutex
	on     bool
	failed string
}

func newAutoUpdateState() *autoUpdateState { return &autoUpdateState{} }

// autoUpdateEnabled сообщает, включено ли автообновление.
func (s *Server) autoUpdateEnabled() bool {
	s.autoUpdate.mu.RLock()
	defer s.autoUpdate.mu.RUnlock()
	return s.autoUpdate.on
}

// autoUpdateFailedVersion возвращает версию, на которой автообновление уже
// не сработало (пустая строка — неудач не было).
func (s *Server) autoUpdateFailedVersion() string {
	s.autoUpdate.mu.RLock()
	defer s.autoUpdate.mu.RUnlock()
	return s.autoUpdate.failed
}

// LoadUpdateSettings читает настройки автообновления из БД.
// Вызывается из main при старте, после подключения к БД.
func (s *Server) LoadUpdateSettings(ctx context.Context) error {
	st := s.getStore()
	if st == nil {
		return nil
	}
	var firstErr error
	if raw, err := st.GetSetting(ctx, autoUpdateKey); err == nil {
		// Некорректное значение игнорируем: автообновление остаётся выключенным.
		if on, perr := strconv.ParseBool(raw); perr == nil {
			s.autoUpdate.mu.Lock()
			s.autoUpdate.on = on
			s.autoUpdate.mu.Unlock()
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		firstErr = err
	}
	if raw, err := st.GetSetting(ctx, autoUpdateFailedKey); err == nil {
		s.autoUpdate.mu.Lock()
		s.autoUpdate.failed = raw
		s.autoUpdate.mu.Unlock()
	} else if !errors.Is(err, store.ErrNotFound) && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// saveAutoUpdate сохраняет настройку в БД и применяет её на лету.
func (s *Server) saveAutoUpdate(ctx context.Context, st store.Store, on bool, uid int64) error {
	if err := st.SetSetting(ctx, autoUpdateKey, strconv.FormatBool(on), uid); err != nil {
		return err
	}
	s.autoUpdate.mu.Lock()
	s.autoUpdate.on = on
	s.autoUpdate.mu.Unlock()
	return nil
}

// markAutoUpdateFailed запоминает версию, на которой попытка не удалась,
// чтобы не повторять её каждую ночь.
func (s *Server) markAutoUpdateFailed(ctx context.Context, version string) {
	s.autoUpdate.mu.Lock()
	s.autoUpdate.failed = version
	s.autoUpdate.mu.Unlock()
	if st := s.getStore(); st != nil {
		if err := st.SetSetting(ctx, autoUpdateFailedKey, version, 0); err != nil {
			s.log.Warn("автообновление: сохранение неудачной версии", "err", err)
		}
	}
}

// handleSaveAutoUpdate — POST /settings/update/auto: переключатель
// «Автообновление» в разделе «Обновления».
func (s *Server) handleSaveAutoUpdate(w http.ResponseWriter, r *http.Request) {
	back := "/settings?sec=updates&lang=" + resolveLang(r)
	st := s.getStore()
	if st == nil {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	on := r.PostFormValue("auto") == "1"
	var uid int64
	if u := currentUser(r); u != nil {
		uid = u.ID
	}
	if err := s.saveAutoUpdate(r.Context(), st, on, uid); err != nil {
		s.log.Error("автообновление: сохранение настройки", "err", err)
		http.Redirect(w, r, back+"&upd=failed#version", http.StatusSeeOther)
		return
	}
	s.log.Info("автообновление: настройка", "включено", on)
	if on {
		http.Redirect(w, r, back+"&upd=auto_on#version", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, back+"&upd=auto_off#version", http.StatusSeeOther)
}

// StartAutoUpdate запускает фоновый цикл автообновления до отмены ctx.
func (s *Server) StartAutoUpdate(ctx context.Context) {
	s.GoBackground(func() {
		ticker := time.NewTicker(autoUpdatePollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.autoUpdateTick(ctx)
			}
		}
	})
}

// inAutoUpdateWindow сообщает, попадает ли момент времени в ночное окно
// автоустановки.
func inAutoUpdateWindow(t time.Time) bool {
	h := t.Hour()
	return h >= autoUpdateWindowStart && h < autoUpdateWindowEnd
}

// autoUpdateWanted решает, нужно ли применять обновление прямо сейчас.
//
// Вся логика условий собрана в одной чистой функции: её проверяет тест,
// а autoUpdateStep лишь спрашивает ответ перед запуском обновления.
//   - on — включено ли автообновление в настройках;
//   - hasPath — есть ли чем обновлять (Docker OTA или подмена бинарника);
//   - now — текущий момент (окно 03:00–05:00);
//   - latest — версия последнего релиза (пустая, если обновления нет);
//   - failed — версия, на которой автообновление уже падало.
func autoUpdateWanted(on, hasPath bool, now time.Time, latest, failed string) bool {
	if !on || !hasPath || latest == "" {
		return false
	}
	if !inAutoUpdateWindow(now) {
		return false
	}
	// Версию, на которой попытка уже не удалась, не повторяем: иначе
	// каждую ночь запускалась бы одна и та же неудачная попытка.
	return failed != latest
}

// autoUpdateTick — один шаг автообновления (текущее время).
func (s *Server) autoUpdateTick(ctx context.Context) {
	s.autoUpdateStep(ctx, time.Now())
}

// autoUpdateStep — шаг автообновления на заданный момент времени
// (момент передан параметром, чтобы окно проверялось тестом).
func (s *Server) autoUpdateStep(ctx context.Context, now time.Time) {
	if s.cfg.DemoMode || !s.autoUpdateEnabled() {
		return
	}
	upd := s.getUpdater()
	if upd == nil {
		return
	}
	ota := updateInContainer() && s.dockerOTAEnabled()
	st := upd.Status()
	if !ota && !st.CanSelfUpdate {
		// Обновлять нечем: контейнер без docker-сокета (или бинарник
		// защищён от записи). Молча ждём, пока администратор обновит вручную.
		return
	}
	// Вне ночного окна ничего не делаем — и в сеть не ходим.
	if !inAutoUpdateWindow(now) {
		return
	}
	if !st.UpdateAvailable || st.LatestVersion == "" {
		// Нужной версии в кэше нет: спрашиваем GitHub, но не чаще раза в час.
		if st.LastCheckedAt.IsZero() || now.Sub(st.LastCheckedAt) > autoUpdateRecheckInterval {
			checked, err := upd.CheckNow(ctx)
			if err != nil {
				s.log.Warn("автообновление: проверка релиза", "err", err)
				return
			}
			st = checked
		}
	}
	// После проверки релиза обновления может и не быть (версия последняя).
	if !st.UpdateAvailable || st.LatestVersion == "" {
		return
	}
	if !autoUpdateWanted(s.autoUpdateEnabled(), true, now, st.LatestVersion, s.autoUpdateFailedVersion()) {
		return
	}
	s.log.Info("автообновление: применяем", "версия", st.LatestVersion, "docker", ota)
	if ota {
		version := st.LatestVersion
		_, err := s.startDockerOTAWithResult(ctx, true, func(phase, message string) {
			// Результат приходит уже после завершения helper'а: фиксируем
			// реальный исход (done/failed), а не факт запуска.
			cbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if phase == "done" {
				_ = storeOTAAttemptDetail("")
				s.logEvent(cbCtx, store.EventInfo, eventUpdateApplied,
					map[string]string{"version": version})
				return
			}
			s.log.Warn("автообновление: OTA завершилась неудачей", "version", version, "error", message)
			if message != "" {
				_ = storeOTAAttemptDetail(message)
			}
			s.markAutoUpdateFailed(cbCtx, version)
		})
		if err != nil {
			if errors.Is(err, ErrDockerRunning) {
				return // идёт другая операция обновления (ручная)
			}
			s.log.Warn("автообновление: запуск OTA", "err", err)
			_ = storeOTAAttemptDetail(err.Error())
			s.markAutoUpdateFailed(ctx, version)
			return
		}
		// Событие update.applied и очистка прошлой неудачи — только в
		// callback watchOTA после фактического завершения helper'а.
		return
	}
	if err := upd.Apply(ctx); err != nil {
		s.log.Warn("автообновление: применение", "err", err)
		s.markAutoUpdateFailed(ctx, st.LatestVersion)
		return
	}
	s.logEvent(ctx, store.EventInfo, eventUpdateApplied,
		map[string]string{"version": st.LatestVersion})
}
