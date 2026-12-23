package web

// Расписание автоматического сканирования библиотеки (раздел «Настройки →
// Сканирование»). Устроено так же, как расписание резервного копирования:
// одно поле с выражением cron из пяти полей, пусто — выключено.
//
// Отсчёт идёт от последнего сканирования (scan.last), а до первого — от
// запуска процесса: включённое расписание ждёт своего слота, а не бежит
// сканировать сразу. Пропущенные за время простоя слоты не догоняются
// пачкой — срабатывает один раз.

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/iAHTOH/eopds/internal/platform/cron"
	"github.com/iAHTOH/eopds/internal/store"
)

// scanScheduleKey — расписание автоматического сканирования в формате cron
// (пять полей: минута час день месяц день недели). Пусто — выключено.
const scanScheduleKey = "scan.schedule"

// loadScanSchedule возвращает выражение расписания сканирования ("" — выкл).
func loadScanSchedule(ctx context.Context, st store.Store) string {
	raw, err := st.GetSetting(ctx, scanScheduleKey)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(raw)
}

// handleSaveScanSchedule — POST /settings/scan/schedule: сохранить
// расписание сканирования. Неверное выражение не сохраняется: страница
// возвращает плашку с указанием поля, в котором ошибка.
func (s *Server) handleSaveScanSchedule(w http.ResponseWriter, r *http.Request) {
	back := "/settings?sec=scan&lang=" + resolveLang(r)
	st := s.getStore()
	if st == nil {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	schedule := strings.TrimSpace(r.PostFormValue("schedule"))
	if schedule != "" {
		sched, err := cron.Parse(schedule)
		if err != nil {
			field := cron.FieldSyntax
			if pe, ok := err.(*cron.ParseError); ok {
				field = pe.Field
			}
			s.log.Info("сканирование: неверное расписание", "значение", schedule, "err", err)
			http.Redirect(w, r, back+"&scan_err=schedule_bad&scan_field="+string(field)+
				"#scan-schedule", http.StatusSeeOther)
			return
		}
		schedule = sched.String()
	}
	var uid int64
	if u := currentUser(r); u != nil {
		uid = u.ID
	}
	if err := st.SetSetting(r.Context(), scanScheduleKey, schedule, uid); err != nil {
		s.log.Warn("сканирование: сохранение расписания", "err", err)
		http.Redirect(w, r, back+"&scan_err=save#scan-schedule", http.StatusSeeOther)
		return
	}
	s.log.Info("сканирование: расписание сохранено", "расписание", schedule)
	http.Redirect(w, r, back+"&scan_ok=1#scan-schedule", http.StatusSeeOther)
}

// scanDue решает, пора ли запускать сканирование по расписанию: сработал
// ли слот выражения после точки отсчёта base. base — время последнего
// сканирования, а до первого — время запуска процесса.
func scanDue(now time.Time, sched *cron.Schedule, base time.Time) bool {
	return backupDue(now, sched, base)
}

// scanTick — один шаг расписания сканирования.
func (s *Server) scanTick(ctx context.Context, now time.Time) {
	st := s.getStore()
	if st == nil {
		return
	}
	spec := loadScanSchedule(ctx, st)
	if spec == "" {
		return
	}
	sched, err := cron.Parse(spec)
	if err != nil {
		s.log.Warn("сканирование: расписание не разобрано", "значение", spec, "err", err)
		return
	}
	// Отсчёт — от последнего сканирования, а до него — от запуска процесса.
	base := s.bootAt
	if sum, ok := loadScanSummary(ctx, st); ok {
		if t, perr := time.Parse(time.RFC3339, sum.StartedAt); perr == nil {
			base = t
		}
	}
	if !scanDue(now, &sched, base) {
		return
	}
	paths, err := loadScanPaths(ctx, st)
	if err != nil {
		s.log.Warn("сканирование: расписание не прочитало каталоги", "err", err)
		return
	}
	switch code := s.startScan(ctx, st, paths, 0, false, true); code {
	case scanStartOK, scanStartBusy:
		// Запущено или уже идёт другое сканирование — в обоих случаях
		// попытка учтена, следующая будет по расписанию.
		return
	default:
		// Каталогов нет или они недоступны: расписание не сдвигаем, но и не
		// пишем в журнал каждую минуту — не чаще раза в час.
		if s.scanScheduleWarned(now) {
			s.log.Warn("сканирование по расписанию: запуск не удался", "код", code, "каталоги", paths)
		}
	}
}
