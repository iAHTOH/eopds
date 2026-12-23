package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/iAHTOH/eopds/internal/service/scanning/scansvc"
	"github.com/iAHTOH/eopds/internal/store"
)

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
	// scheduleWarned — когда последний раз писали в журнал о неудачном
	// плановом запуске (чтобы не повторять предупреждение каждую минуту).
	scheduleWarned time.Time
}

func newScanState() *scanState { return &scanState{} }

// scanScheduleWarned сообщает, можно ли сейчас записать в журнал
// предупреждение о неудачном плановом запуске: не чаще раза в час.
func (s *Server) scanScheduleWarned(now time.Time) bool {
	s.scan.mu.Lock()
	defer s.scan.mu.Unlock()
	if !s.scan.scheduleWarned.IsZero() && now.Sub(s.scan.scheduleWarned) < time.Hour {
		return false
	}
	s.scan.scheduleWarned = now
	return true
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

func (st *scanState) wasCancelled() bool {
	st.mu.RLock()
	defer st.mu.RUnlock()
	return st.cancelled
}

// begin отмечает запуск сканирования. false — уже идёт.
func (st *scanState) begin(cancel context.CancelFunc) bool {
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
	st.cancel = cancel
	st.cancelled = false
	return true
}

func (st *scanState) setProgress(p scansvc.Progress) {
	st.mu.Lock()
	st.progress = p
	st.mu.Unlock()
}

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

// runScanBg выполняет сканирование в фоне. Контекст — фоновый (не запроса),
// чтобы скан не обрывался при закрытии браузера.
func (s *Server) runScanBg(ctx context.Context, cancel context.CancelFunc, roots []string, uid int64, fullRescan, useINPX, importRestricted bool) {
	defer cancel()
	// scan.begin уже вызван в handleScanRun
	st := s.getStore()
	if st == nil {
		s.scan.finish(nil)
		return
	}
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
		// Журнал сканера подчиняется текущему уровню из «Настройки → Журнал».
		// При обычных настройках (info) диагностика не пишется вовсе, при
		// debug — включается без правки кода и перезапуска контейнера.
		Logger:     s.scanLoggerFor(),
		FullRescan: fullRescan,
		UseINPX:    useINPX,
		// Изъятые книги (DEL=1 без живой копии) импортируем только при INPX:
		// в файловом обходе признак DEL отсутствует.
		ImportRestricted: importRestricted,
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
		OnEmptyFile: func(path string) {
			s.logEventUser(ctx, runUser, store.EventWarn, "scan.empty_file", map[string]string{"path": path})
		},
	})
	summaryCtx, cancelSummary := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelSummary()
	defer s.scan.finish(err)
	if err != nil {
		res.ImportErrors++
		s.log.Error("scan: run", "err", err)
		s.logEventUser(summaryCtx, runUser, store.EventError, "scan.error",
			map[string]string{"path": strings.Join(roots, ", "), "error": err.Error()})
	}
	s.log.Info("сканирование завершено (фон)",
		"found", res.BooksFound, "created", res.BooksCreated, "updated", res.BooksUpdated,
		"skipped", res.Skipped, "errors", res.ImportErrors, "elapsed", res.Elapsed.String())

	// Сохраняем итог для дашборда (scan.last).
	summary := ScanSummary{
		StartedAt:    res.StartedAt.UTC().Format(time.RFC3339),
		ElapsedMS:    res.Elapsed.Milliseconds(),
		Found:        res.BooksFound,
		Parsed:       &res.BooksParsed,
		Created:      res.BooksCreated,
		Updated:      res.BooksUpdated,
		ImportErrors: res.ImportErrors,
		Skipped:      res.Skipped,
		Cancelled:    res.Cancelled,
	}
	if enc, jerr := json.Marshal(summary); jerr == nil {
		if serr := st.SetSetting(summaryCtx, scanLastKey, string(enc), uid); serr != nil {
			s.log.Warn("scan: save summary", "err", serr)
		}
	}
}
