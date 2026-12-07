package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/platform/logx"
	"github.com/iAHTOH/eopds/internal/service/scanning/scansvc"
	"github.com/iAHTOH/eopds/internal/store"
)

// ScanStateSnapshot — снимок состояния фонового сканирования (для /scan/status).
type ScanStateSnapshot struct {
	Running    bool   `json:"running"`
	StartedAt  string `json:"started_at,omitempty"` // RFC3339
	FinishedAt string `json:"finished_at,omitempty"`
	Found      int64  `json:"found"`
	Parsed     int64  `json:"parsed"`
	Created    int64  `json:"created"`
	Updated    int64  `json:"updated"`
	Errors     int64  `json:"errors"`
	Skipped    int64  `json:"skipped"`
	HasRun     bool   `json:"has_run"` // было ли хотя бы одно сканирование
	LastError  string `json:"last_error,omitempty"`
	Cancelled  bool   `json:"cancelled,omitempty"` // последний скан прерван пользователем
}

// scanState — состояние единственного фонового сканирования.
// Скан живёт независимо от HTTP-запроса (может длиться часами),
// поэтому состояние хранится на сервере и опрашивается из UI.
type scanState struct {
	mu         sync.RWMutex
	running    bool
	startedAt  time.Time
	finishedAt time.Time
	progress   scansvc.Progress
	hasRun     bool
	lastError  string
	// cancel прерывает текущий скан (контекст передаётся в scansvc).
	cancel context.CancelFunc
	// cancelled — пользователь нажал «Остановить» (скан завершился не сам).
	cancelled bool
}

func newScanState() *scanState { return &scanState{} }

// begin отмечает запуск сканирования. false — уже идёт.
// Полученный cancel передаётся в контекст scansvc (см. takeCancel).
func (st *scanState) trackCancel(cancel context.CancelFunc) {
	st.mu.Lock()
	st.cancel = cancel
	st.mu.Unlock()
}

// cancelScan прерывает текущее сканирование. false — скан не идёт.
func (st *scanState) cancelScan() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.running || st.cancel == nil {
		return false
	}
	st.cancelled = true
	st.cancel()
	st.cancel = nil
	return true
}

// wasCancelled сообщает, был ли текущий/последний скан прерван пользователем.
func (st *scanState) wasCancelled() bool {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return st.cancelled
}

// begin отмечает запуск сканирования. false — уже идёт.
func (st *scanState) begin() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.running {
		return false
	}
	st.running = true
	st.hasRun = true
	st.startedAt = time.Now()
	st.finishedAt = time.Time{}
	st.progress = scansvc.Progress{}
	st.lastError = ""
	st.cancel = nil
	st.cancelled = false
	return true
}

// setProgress обновляет счётчики по мере обработки книг.
func (st *scanState) setProgress(p scansvc.Progress) {
	st.mu.Lock()
	st.progress = p
	st.mu.Unlock()
}

// finish завершает сканирование (в т.ч. с ошибкой).
func (st *scanState) finish(err error) {
	st.mu.Lock()
	st.running = false
	st.finishedAt = time.Now()
	st.cancel = nil
	if err != nil {
		st.lastError = err.Error()
	}
	st.mu.Unlock()
}

// snapshot возвращает текущее состояние для UI.
func (st *scanState) snapshot() ScanStateSnapshot {
	st.mu.RLock()
	defer st.mu.RUnlock()
	s := ScanStateSnapshot{
		Running:   st.running,
		Found:     st.progress.Found,
		Parsed:    st.progress.Parsed,
		Skipped:   st.progress.Skipped,
		Created:   st.progress.Created,
		Updated:   st.progress.Updated,
		Errors:    st.progress.Errors,
		HasRun:    st.hasRun,
		LastError: st.lastError,
		Cancelled: st.cancelled,
	}
	if !st.startedAt.IsZero() {
		s.StartedAt = st.startedAt.UTC().Format(time.RFC3339)
	}
	if !st.finishedAt.IsZero() {
		s.FinishedAt = st.finishedAt.UTC().Format(time.RFC3339)
	}
	return s
}

// handleScanStatus отдаёт JSON-снимок фонового сканирования (для поллинга).
func (s *Server) handleScanStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.scan.snapshot())
}

// handleScanCancel останавливает фоновое сканирование по просьбе администратора.
// Прерванный скан сохраняет уже импортированные книги (пачки коммитятся
// по ходу), а итог пишется в scan.last как обычно.
func (s *Server) handleScanCancel(w http.ResponseWriter, r *http.Request) {
	back := "/settings?sec=scan&lang=" + resolveLang(r) + "#run"
	if r.Header.Get("Accept") == "application/json" ||
		strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") && r.PostFormValue("json") == "1" {
		ok := s.scan.cancelScan()
		writeJSON(w, http.StatusOK, map[string]bool{"stopped": ok})
		return
	}
	if s.scan.cancelScan() {
		s.log.Info("сканирование остановлено пользователем")
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// scanLogger возвращает логгер сканера в соответствии с уровнем журнала
// сервиса (EOPDS_LOG_LEVEL / секция log в config.json).
//
// Зачем не всегда LevelInfo: сканер пишет Debugf на каждую обработанную
// книгу, а также Infof на старте/финише. Диагностика полезна при разборе
// проблем, но при обычной работе она только занимает место в журнале и
// тратит CPU на форматирование строк. Поэтому уровень берётся из общего
// конфига: "debug" включает всё, "warn"/"error" отключает сводки.
func scanLogger(cfg config.Config) *logx.Logger {
	switch config.NormalizeLogLevel(cfg.LogLevel) {
	case config.LogLevelDebug:
		return logx.New(logx.LevelDebug)
	case config.LogLevelWarn:
		return logx.New(logx.LevelWarn)
	case config.LogLevelError:
		return logx.New(logx.LevelError)
	default:
		return logx.New(logx.LevelInfo)
	}
}

// runScanBg выполняет сканирование в фоне. Контекст — фоновый (не запроса),
// чтобы скан не обрывался при закрытии браузера.
func (s *Server) runScanBg(roots []string, uid int64, fullRescan, useINPX bool) {
	// scan.begin уже вызван в handleScanRun
	st := s.getStore()
	if st == nil {
		s.scan.finish(nil)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	// Отмена — через кнопку «Остановить» (POST /scan/cancel).
	s.scan.trackCancel(cancel)
	defer cancel()
	// Пользователь-инициатор (для сообщений системы); может отсутствовать.
	var runUser *store.User
	if uid > 0 {
		runUser, _ = st.GetUserByID(ctx, uid)
	}

	res, err := scansvc.Run(ctx, st, scansvc.Options{
		Roots:   roots,
		Workers: 0,
		Zip:     true,
		Exts:    defaultScanExts,
		// Журнал сканера подчиняется общему уровню (EOPDS_LOG_LEVEL).
		// При обычных настройках (info) диагностика не пишется вовсе, при
		// debug — включается без правки кода и перезапуска с другими флагами.
		Logger:     scanLogger(s.cfg),
		FullRescan: fullRescan,
		UseINPX:    useINPX,
		// Изъятые книги (DEL=1 без живой копии) импортируем только при INPX:
		// в файловом обходе признак DEL отсутствует.
		ImportRestricted: useINPX && loadScanImportRestricted(ctx, st),
		OnProgress: func(p scansvc.Progress) {
			s.scan.setProgress(p)
		},
		OnError: func(relpath, filename, errmsg string) {
			path := relpath
			if filename != "" {
				if path != "" {
					path += "/"
				}
				path += filename
			}
			s.logEventUser(ctx, runUser, store.EventError, "scan.error",
				map[string]string{"path": path, "error": errmsg})
		},
	})
	if err != nil {
		s.log.Error("scan: run", "err", err)
	}
	s.scan.finish(err)
	s.log.Info("сканирование завершено (фон)",
		"found", res.BooksFound, "created", res.BooksCreated, "updated", res.BooksUpdated,
		"skipped", res.Skipped, "errors", res.ImportErrors, "elapsed", res.Elapsed.String())

	// Сохраняем итог для дашборда (scan.last).
	summary := ScanSummary{
		StartedAt:    res.StartedAt.UTC().Format(time.RFC3339),
		ElapsedMS:    res.Elapsed.Milliseconds(),
		Found:        res.BooksFound,
		Created:      res.BooksCreated,
		Updated:      res.BooksUpdated,
		ImportErrors: res.ImportErrors,
		Skipped:      res.Skipped,
	}
	if enc, jerr := json.Marshal(summary); jerr == nil {
		if serr := st.SetSetting(ctx, scanLastKey, string(enc), uid); serr != nil {
			s.log.Warn("scan: save summary", "err", serr)
		}
	}
}
