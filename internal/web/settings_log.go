package web

// Настройки журнала для раздела «Настройки → Журнал».
//
// Уровень хранится в БД (ключ log.level), а не только в ENV: администратор
// должен уметь включить подробный журнал из веба, не редактируя compose и
// не перезапуская контейнер. ENV остаётся стартовым значением (удобно для
// развёртывания), но UI-значение приоритетнее и применяется на лету.

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/platform/logx"
	"github.com/iAHTOH/eopds/internal/store"
)

// slogLevel переводит строковый уровень в slog.Level.
// Значение предварительно нормализуется через config.NormalizeLogLevel,
// поэтому неизвестное сюда не попадает; на всякий случай даём info.
func slogLevel(level string) slog.Level {
	switch config.NormalizeLogLevel(level) {
	case config.LogLevelError:
		return slog.LevelError
	case config.LogLevelWarn:
		return slog.LevelWarn
	case config.LogLevelDebug:
		return slog.LevelDebug
	default:
		return slog.LevelInfo
	}
}

// logLevelKey — ключ настройки уровня журнала в settings.
const logLevelKey = "log.level"

// logHTTPKey — ключ настройки «писать строку на каждый HTTP-запрос».
const logHTTPKey = "log.http"

// logState хранит текущие настройки журнала и позволяет менять их на лету.
//
// Уровень должен меняться без перезапуска, поэтому:
//   - slog получает LevelVar (меняется атомарно);
//   - сканер получает logx.Logger через функцию, читающую текущий уровень.
type logState struct {
	mu    sync.RWMutex
	level string // нормализованный уровень: error|warn|info|debug
	http  bool   // журнал HTTP-запросов

	// slogLevel управляет уровнем slog (веб-сервер).
	slogLevel *slog.LevelVar
}

// newLogState создаёт состояние с уровнем из конфига.
func newLogState(cfg config.Config) *logState {
	lv := &slog.LevelVar{}
	lv.Set(slogLevel(cfg.LogLevel))
	return &logState{
		level:     config.NormalizeLogLevel(cfg.LogLevel),
		http:      cfg.LogHTTPRequests,
		slogLevel: lv,
	}
}

// SlogLevelVar возвращает LevelVar для HandlerOptions: при смене уровня
// через UI он применится сразу, без пересоздания логгера.
func (s *Server) SlogLevelVar() *slog.LevelVar {
	return s.logs.slogLevel
}

// logLevel возвращает текущий уровень журнала (для шаблона и сканера).
func (s *Server) logLevel() string {
	s.logs.mu.RLock()
	defer s.logs.mu.RUnlock()
	return s.logs.level
}

// logHTTPEnabled сообщает, включён ли построчный журнал запросов.
func (s *Server) logHTTPEnabled() bool {
	s.logs.mu.RLock()
	defer s.logs.mu.RUnlock()
	return s.logs.http
}

// applyLogLevel меняет уровень журнала на лету.
func (s *Server) applyLogLevel(level string) {
	lvl := config.NormalizeLogLevel(level)
	s.logs.mu.Lock()
	s.logs.level = lvl
	s.logs.mu.Unlock()
	s.logs.slogLevel.Set(slogLevel(lvl))
}

// LoadLogSettings читает настройки журнала из БД поверх конфига.
// Вызывается из main при старте, после подключения к БД.
func (s *Server) LoadLogSettings(ctx context.Context) error {
	st := s.getStore()
	if st == nil {
		return nil
	}
	var firstErr error
	if raw, err := st.GetSetting(ctx, logLevelKey); err == nil {
		// Некорректное значение в БД игнорируем: действует значение из конфига.
		if config.ValidLogLevel(raw) {
			s.applyLogLevel(raw)
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		firstErr = err
	}
	if raw, err := st.GetSetting(ctx, logHTTPKey); err == nil {
		if b, perr := strconv.ParseBool(raw); perr == nil {
			s.logs.mu.Lock()
			s.logs.http = b
			s.logs.mu.Unlock()
		}
	} else if !errors.Is(err, store.ErrNotFound) && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// loadLogSettings оставлен как внутренний синоним (для тестов и вызовов
// из пакета) — см. LoadLogSettings.
func (s *Server) loadLogSettings(ctx context.Context, st store.Store) {
	if st == nil {
		return
	}
	if raw, err := st.GetSetting(ctx, logLevelKey); err == nil {
		if config.ValidLogLevel(raw) {
			s.applyLogLevel(raw)
		}
	}
	if raw, err := st.GetSetting(ctx, logHTTPKey); err == nil {
		if b, perr := strconv.ParseBool(raw); perr == nil {
			s.logs.mu.Lock()
			s.logs.http = b
			s.logs.mu.Unlock()
		}
	}
}

// saveLogSettings сохраняет настройки журнала в БД и применяет их.
func (s *Server) saveLogSettings(ctx context.Context, st store.Store, level string, httpOn bool, uid int64) error {
	lvl := config.NormalizeLogLevel(level)
	if err := st.SetSetting(ctx, logLevelKey, lvl, uid); err != nil {
		return err
	}
	if err := st.SetSetting(ctx, logHTTPKey, strconv.FormatBool(httpOn), uid); err != nil {
		return err
	}
	s.applyLogLevel(lvl)
	s.logs.mu.Lock()
	s.logs.http = httpOn
	s.logs.mu.Unlock()
	return nil
}

// scanLoggerFor возвращает логгер сканера с ТЕКУЩИМ уровнем журнала.
//
// Читаем уровень в момент запуска скана: если администратор включил debug,
// следующий скан будет подробным без перезапуска контейнера.
func (s *Server) scanLoggerFor() *logx.Logger {
	switch s.logLevel() {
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

// logData заполняет данные раздела «Журнал».
func (s *Server) logData(r *http.Request, data map[string]any) {
	data["LogLevel"] = s.logLevel()
	data["LogHTTP"] = s.logHTTPEnabled()
	data["LogLevels"] = []string{
		config.LogLevelError,
		config.LogLevelWarn,
		config.LogLevelInfo,
		config.LogLevelDebug,
	}
	if e := r.URL.Query().Get("log_saved"); e == "1" {
		data["LogSaved"] = true
	}
	if e := r.URL.Query().Get("log_err"); e != "" {
		data["LogErr"] = e
	}
}

// handleSaveLogSettings сохраняет настройки журнала из раздела «Журнал».
//
// Меняется на лету: уровень slog (LevelVar) и флаг журнала запросов
// применяются сразу. Следующий запуск сканера получит новый уровень тоже.
func (s *Server) handleSaveLogSettings(w http.ResponseWriter, r *http.Request) {
	back := "/settings?sec=log&lang=" + resolveLang(r)
	st := s.getStore()
	if st == nil {
		http.Redirect(w, r, back+"&log_err=no_db", http.StatusSeeOther)
		return
	}
	level := strings.TrimSpace(r.PostFormValue("level"))
	if !config.ValidLogLevel(level) {
		// Молча подставлять значение нельзя: администратор должен знать,
		// что ввод отклонён, а не думать, что уровень применён.
		http.Redirect(w, r, back+"&log_err=bad_level", http.StatusSeeOther)
		return
	}
	httpOn := r.PostFormValue("http") == "1"
	var uid int64
	if u := currentUser(r); u != nil {
		uid = u.ID
	}
	if err := s.saveLogSettings(r.Context(), st, level, httpOn, uid); err != nil {
		s.log.Error("настройки журнала: сохранение", "err", err)
		http.Redirect(w, r, back+"&log_err=save", http.StatusSeeOther)
		return
	}
	s.log.Info("настройки журнала сохранены", "level", level, "http_requests", httpOn)
	http.Redirect(w, r, back+"&log_saved=1", http.StatusSeeOther)
}
