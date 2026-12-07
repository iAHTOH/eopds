package web

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/store"
)

// saveScanInputsFromRun сохраняет каталоги и флаг INPX, присланные формой
// запуска сканирования, и возвращает каталоги для этого запуска.
//
// Отдельной кнопки «Сохранить» на странице сканирования нет: настройки
// применяются в момент нажатия «Запустить сканирование». Если форма не
// прислала полей (например, старый клиент или прямой POST), используются
// ранее сохранённые значения.
func (s *Server) saveScanInputsFromRun(w http.ResponseWriter, r *http.Request, st store.Store) ([]string, error) {
	ctx := r.Context()

	// Каталоги из формы (может быть несколько полей path).
	var paths []string
	seen := map[string]bool{}
	for _, p := range r.PostForm["path"] {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		paths = append(paths, p)
	}
	formHasPaths := len(paths) > 0

	// Если полей не было — работаем с сохранёнными каталогами.
	if !formHasPaths {
		saved, err := loadScanPaths(ctx, st)
		if err != nil {
			return nil, err
		}
		return saved, nil
	}

	// Проверка абсолютности (как и раньше): относительные пути не сохраняем.
	for _, p := range paths {
		if !strings.HasPrefix(p, "/") {
			s.log.Warn("scan: путь не абсолютный, настройки не сохранены", "path", p)
			saved, _ := loadScanPaths(ctx, st)
			return saved, nil
		}
	}

	var uid int64
	if u := currentUser(r); u != nil {
		uid = u.ID
	}

	enc, _ := json.Marshal(paths)
	if err := st.SetSetting(ctx, scanPathsKey, string(enc), uid); err != nil {
		return nil, err
	}

	// Флаг INPX: пришёл — сохраняем как есть, не пришёл — не трогаем,
	// чтобы прямой POST /scan/run не сбрасывал настройку.
	if v, ok := r.PostForm["use_inpx"]; ok {
		flag := "0"
		if len(v) > 0 && strings.TrimSpace(v[0]) == "1" {
			flag = "1"
		}
		if err := st.SetSetting(ctx, scanUseINPXKey, flag, uid); err != nil {
			s.log.Warn("scan: save use_inpx", "err", err)
		}
	}

	// Импорт изъятых книг (DEL=1 без живой копии). Как и INPX: пришёл —
	// сохраняем, не пришёл — не трогаем.
	if v, ok := r.PostForm["import_restricted"]; ok {
		flag := "0"
		if len(v) > 0 && strings.TrimSpace(v[0]) == "1" {
			flag = "1"
		}
		if err := st.SetSetting(ctx, scanImportRestrictedKey, flag, uid); err != nil {
			s.log.Warn("scan: save import_restricted", "err", err)
		}
	}

	// Дублируем каталоги в config.json (единый источник при перезапуске).
	s.mu.Lock()
	s.cfg.ScanPaths = paths
	cfgSnap := s.cfg
	s.mu.Unlock()
	if err := config.SaveConfigFile(cfgSnap.ConfigDir, cfgSnap); err != nil {
		s.log.Warn("scan: не удалось сохранить config.json", "err", err)
	}
	s.log.Info("настройки сканирования сохранены при запуске", "count", len(paths))
	return paths, nil
}
