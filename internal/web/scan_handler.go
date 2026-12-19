package web

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/iAHTOH/eopds/internal/store"
)

// defaultScanExts — расширения книг по умолчанию для веб-сканирования.
var defaultScanExts = []string{".fb2", ".fb2.zip"}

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
	// Пути хранятся как ввёл пользователь (обычно абсолютные пути на хосте);
	// для доступа из контейнера резолвим их в контейнерный корень.
	var roots []string
	missing := make(map[string]string)
	available := 0
	for _, p := range paths {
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
		s.log.Warn("scan: нет доступных каталогов", "missing", missing)
		for path, message := range missing {
			s.logEventUser(r.Context(), currentUser(r), store.EventError, "scan.error",
				map[string]string{"path": path, "error": message})
		}
		http.Redirect(w, r, back+"&scan_err=no_dir", http.StatusSeeOther)
		return
	}

	// Устанавливаем функцию отмены одновременно с признаком запуска.
	ctx, cancel := context.WithCancel(context.Background())
	if !s.scan.begin(cancel) {
		cancel()
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}

	var uid int64
	if u := currentUser(r); u != nil {
		uid = u.ID
	}
	// Режим «INPX, если он есть»: индексы читаются вместо обхода ZIP.
	// Отсутствие .inpx не ошибка — скан автоматически пойдёт по файлам.
	useINPX := loadScanUseINPX(r.Context(), st)
	importRestricted := useINPX && loadScanImportRestricted(r.Context(), st)

	s.log.Info("сканирование запущено (фон)", "roots", roots, "user", uid,
		"full_rescan", fullRescan, "use_inpx", useINPX)
	go s.runScanBg(ctx, cancel, roots, uid, fullRescan, useINPX, importRestricted)

	http.Redirect(w, r, back, http.StatusSeeOther)
}

// formatDuration форматирует длительность по-человечески (ч/м/с).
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
