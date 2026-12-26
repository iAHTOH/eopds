package web

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/iAHTOH/eopds/internal/store"
)

type ClearStateSnapshot struct {
	Running    bool   `json:"running"`
	Stage      string `json:"stage,omitempty"` // текущий этап (ключ i18n)
	StageName  string `json:"stage_name,omitempty"`
	Step       int    `json:"step"` // номер выполненного этапа
	TotalSteps int    `json:"total_steps"`
	StartedAt  string `json:"started_at,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
	Books      int64  `json:"books"`
	LastError  string `json:"last_error,omitempty"`
	Done       bool   `json:"done"` // очистка завершилась успешно (для плашки)
}

// clearState передаёт прогресс очистки в UI. Очистка большого каталога выполняется вне HTTP-запроса.
type clearState struct {
	mu         sync.RWMutex
	running    bool
	stage      string
	stageName  string
	step       int
	totalSteps int
	startedAt  time.Time
	finishedAt time.Time
	books      int64
	lastError  string
	done       bool
}

func newClearState() *clearState { return &clearState{} }

// begin отмечает начало очистки. false — уже идёт.
func (c *clearState) begin(stages int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running {
		return false
	}
	c.running = true
	c.stage = "prepare"
	c.stageName = ""
	c.step = 0
	c.totalSteps = stages
	c.startedAt = time.Now()
	c.finishedAt = time.Time{}
	c.books = 0
	c.lastError = ""
	c.done = false
	return true
}

func (c *clearState) finish(res store.ClearResult, err error) {
	c.mu.Lock()
	c.running = false
	c.finishedAt = time.Now()
	c.books = res.Books
	c.step = c.totalSteps
	if err != nil {
		c.lastError = err.Error()
		c.stage = "failed"
	} else {
		c.done = true
		c.stage = "done"
	}
	c.mu.Unlock()
}

func (c *clearState) isRunning() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.running
}

func (c *clearState) snapshot() ClearStateSnapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()
	s := ClearStateSnapshot{
		Running:    c.running,
		Stage:      c.stage,
		StageName:  c.stageName,
		Step:       c.step,
		TotalSteps: c.totalSteps,
		Books:      c.books,
		LastError:  c.lastError,
		Done:       c.done,
	}
	if !c.startedAt.IsZero() {
		s.StartedAt = c.startedAt.UTC().Format(time.RFC3339)
	}
	if !c.finishedAt.IsZero() {
		s.FinishedAt = c.finishedAt.UTC().Format(time.RFC3339)
	}
	return s
}

func (s *Server) handleClearStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.clear.snapshot())
}

// clearStageNames — человекочитаемые названия этапов очистки.
// Ключи совпадают с порядком DELETE в store.ClearLibrary.
var clearStageNames = map[string]string{
	"prepare":   "Подготовка",
	"relations": "Удаление связей (авторы, жанры, серии)",
	"aux":       "Удаление производных данных (обложки, закладки)",
	"books":     "Удаление книг",
	"refs":      "Удаление справочников (авторы, серии, жанры)",
	"catalogs":  "Удаление каталогов",
	"commit":    "Фиксация изменений",
	"done":      "Готово",
	"failed":    "Ошибка",
}

// runClearBg выполняет очистку библиотеки в фоне, обновляя этапы.
func (s *Server) runClearBg(ctx context.Context, uid int64, lang string) {
	st := s.getStore()
	if st == nil {
		s.clear.finish(store.ClearResult{}, nil)
		return
	}

	res, err := st.ClearLibraryProgress(ctx, func(stage string) {
		c := s.clear
		c.mu.Lock()
		c.step++
		c.stage = stage
		c.stageName = clearStageNames[stage]
		c.mu.Unlock()
		s.log.Info("очистка библиотеки: этап", "stage", stage)
	})
	if err != nil {
		s.log.Error("settings: clear library", "err", err)
		s.clear.finish(store.ClearResult{}, err)
		return
	}

	// Итоговые записи выполняем с собственным ограниченным контекстом:
	// к моменту завершения очистки общий ctx может быть уже отменён при
	// остановке, но БД ещё открыта до окончания фоновых задач.
	summaryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if serr := st.SetSetting(summaryCtx, scanLastKey, "", uid); serr != nil {
		s.log.Warn("settings: reset scan summary", "err", serr)
	}
	s.logEvent(summaryCtx, store.EventWarn, "lib.clear", map[string]string{
		"books": strconv.FormatInt(res.Books, 10),
	})
	s.log.Info("библиотека очищена", "books", res.Books, "authors", res.Authors)
	s.clear.finish(res, nil)
}
