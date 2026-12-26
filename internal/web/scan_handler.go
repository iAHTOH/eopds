package web

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/iAHTOH/eopds/internal/media/bookformat"
	"github.com/iAHTOH/eopds/internal/store"
)

var defaultScanExts = bookformat.Extensions()

// handleScanRun запускает сканирование каталогов из настроек (scan.paths)
// в ФОНОВОЙ горутине и сразу возвращает пользователя на страницу «Настройки»
// (раздел «Сканирование»).
//
// Скан не привязан к HTTP-запросу: браузер можно закрыть, скан продолжит
// работу (может длиться часы). Прогресс отдаётся через GET /scan/status.
func (s *Server) handleScanRun(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	fullRescan := r.PostFormValue("full") == "1"
	back := "/settings?sec=scan&lang=" + resolveLang(r) + "#run"

	st := s.getStore()
	if st == nil {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}

	// Каталоги и флаг INPX приходят вместе с запуском (отдельной кнопки
	// сохранения нет): сохраняем их, если форма их прислала.
	paths, err := s.saveScanInputsFromRun(w, r, st)
	if err != nil {
		s.log.Error("scan: save paths", "err", err)
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	// Устанавливаем функцию отмены одновременно с признаком запуска.
	var uid int64
	if u := currentUser(r); u != nil {
		uid = u.ID
	}
	switch s.startScan(r.Context(), st, paths, uid, fullRescan, false) {
	case scanStartNoDirs:
		http.Redirect(w, r, back+"&scan_err=no_dir", http.StatusSeeOther)
	case scanStartBusy:
		http.Redirect(w, r, back, http.StatusSeeOther)
	default:
		http.Redirect(w, r, back, http.StatusSeeOther)
	}
}

// Коды отказа запуска сканирования (scanStartOK — сканирование пошло).
const (
	scanStartOK     = ""
	scanStartNoDirs = "no_dir" // ни одного доступного каталога
	scanStartBusy   = "busy"   // сканирование уже идёт
)

// startScan проверяет каталоги и запускает сканирование в фоне. Скан не
// привязан к HTTP-запросу: браузер можно закрыть, скан продолжится.
// uid — инициатор (0 — запуск по расписанию). Ничего не пишет в ответ:
// вызывающий сам решает, куда направить пользователя.
func (s *Server) startScan(ctx context.Context, st store.Store, paths []string, uid int64, fullRescan, scheduled bool) string {
	// Пути хранятся как ввёл пользователь (обычно абсолютные пути на хосте);
	// для доступа из контейнера резолвим их в контейнерный корень.
	var roots []string
	missing := make(map[string]string)
	available := 0
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		p = s.cfg.ResolveLibraryPath(p)
		if p == "" {
			continue
		}
		// Проверяем, что каталог существует и доступен — иначе скан соберёт 0 книг.
		fi, statErr := os.Stat(p)
		if statErr != nil {
			missing[p] = statErr.Error()
		} else if !fi.IsDir() {
			missing[p] = "not a directory"
		} else {
			available++
		}
		roots = append(roots, p)
	}
	if available == 0 {
		// Ни одного существующего каталога — предупреждаем и не запускаем.
		s.log.Warn("scan: нет доступных каталогов", "missing", missing, "scheduled", scheduled)
		var runUser *store.User
		if uid > 0 {
			runUser, _ = st.GetUserByID(ctx, uid)
		}
		for path, message := range missing {
			s.logEventUser(ctx, runUser, store.EventError, "scan.error",
				map[string]string{"path": path, "error": message})
		}
		return scanStartNoDirs
	}

	// Скан живёт на общем контексте приложения: при остановке процесса он
	// отменяется и дожидается завершения до закрытия БД.
	baseCtx := s.appContext()
	if baseCtx.Err() != nil {
		return scanStartBusy
	}
	// Устанавливаем функцию отмены одновременно с признаком запуска.
	scanCtx, cancel := context.WithCancel(baseCtx)
	if !s.scan.begin(cancel) {
		cancel()
		return scanStartBusy
	}

	// Режим «INPX, если он есть»: индексы читаются вместо обхода ZIP.
	// Отсутствие .inpx не ошибка — скан автоматически пойдёт по файлам.
	useINPX := loadScanUseINPX(ctx, st)
	importRestricted := useINPX && loadScanImportRestricted(ctx, st)

	trigger := "manual"
	if scheduled {
		trigger = "schedule"
	}
	s.log.Info("сканирование запущено (фон)", "roots", roots, "user", uid,
		"full_rescan", fullRescan, "use_inpx", useINPX, "trigger", trigger)
	if !s.GoBackground(func() {
		s.runScanBg(scanCtx, cancel, roots, uid, fullRescan, useINPX, importRestricted)
	}) {
		cancel()
		s.scan.finish(nil)
		return scanStartBusy
	}
	return scanStartOK
}

func formatDuration(d time.Duration) string {
	d = d.Round(time.Second)
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	sec := int(d.Seconds()) % 60
	if h > 0 {
		return strconv.Itoa(h) + " ч " + strconv.Itoa(m) + " мин " + strconv.Itoa(sec) + " с"
	}
	if m > 0 {
		return strconv.Itoa(m) + " мин " + strconv.Itoa(sec) + " с"
	}
	return strconv.Itoa(sec) + " с"
}
