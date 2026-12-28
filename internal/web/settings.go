package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/platform/cron"
	"github.com/iAHTOH/eopds/internal/store"
)

// scanPathsKey — ключ настройки со списком каталогов для сканирования (JSON).
const scanPathsKey = "scan.paths"

const scanLastKey = "scan.last"

// scanUseINPXKey — ключ настройки «читать метаданные из INPX-индекса»
// (значение "1" — включено).
const scanUseINPXKey = "scan.use_inpx"

// scanImportRestrictedKey — ключ настройки «импортировать изъятые книги»
// (записи DEL=1 без живой копии). Значение "1" — включено.
const scanImportRestrictedKey = "scan.import_restricted"

// loadScanUseINPX возвращает настройку «использовать INPX» (по умолчанию выкл).
func loadScanUseINPX(ctx context.Context, st store.Store) bool {
	raw, err := st.GetSetting(ctx, scanUseINPXKey)
	if err != nil {
		return false
	}
	return strings.TrimSpace(raw) == "1"
}

// loadScanImportRestricted возвращает настройку «импортировать изъятые книги».
//
// По умолчанию включена (значение в миграции 0004): такие книги попадают в
// каталог с пометкой «ограничено», файлы для них уже лежат в ZIP-архивах.
// Настройка имеет смысл только при чтении INPX — в файловом обходе признака
// DEL нет вовсе.
func loadScanImportRestricted(ctx context.Context, st store.Store) bool {
	raw, err := st.GetSetting(ctx, scanImportRestrictedKey)
	if err != nil {
		return true // настройка ещё не создана — действует значение по умолчанию
	}
	return strings.TrimSpace(raw) != "0"
}

type ScanSummary struct {
	StartedAt    string `json:"started_at"` // RFC3339
	ElapsedMS    int64  `json:"elapsed_ms"` // длительность в мс
	Found        int64  `json:"found"`      // найдено книг
	Parsed       *int64 `json:"parsed,omitempty"`
	Created      int64  `json:"created"`       // добавлено
	Updated      int64  `json:"updated"`       // обновлено
	ImportErrors int64  `json:"import_errors"` // ошибок импорта
	Skipped      int64  `json:"skipped"`       // пропущено (не изменились)
	Cancelled    bool   `json:"cancelled,omitempty"`
}

// loadScanSummary возвращает итог последнего сканирования.
// ok=false, если сканирование ещё не выполнялось.
func loadScanSummary(ctx context.Context, st store.Store) (ScanSummary, bool) {
	raw, err := st.GetSetting(ctx, scanLastKey)
	if err != nil || raw == "" {
		return ScanSummary{}, false
	}
	var s ScanSummary
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return ScanSummary{}, false
	}
	return s, true
}

// loadScanPaths возвращает список каталогов сканирования из настроек.
// Пустой список, если ещё не задан.
func loadScanPaths(ctx context.Context, st store.Store) ([]string, error) {
	raw, err := st.GetSetting(ctx, scanPathsKey)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return []string{}, nil
		}
		return nil, err
	}
	var paths []string
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &paths); err != nil {
			// повреждённое значение — отдаём пустой список
			return []string{}, nil
		}
	}
	// минимум одно поле для формы
	if len(paths) == 0 {
		paths = []string{""}
	}
	return paths, nil
}

func (s *Server) handleSaveScanPaths(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	u := currentUser(r)
	var uid int64
	if u != nil {
		uid = u.ID
	}

	// Берём все поля path, чистим пустые/дубликаты.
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

	// Валидация: путь должен быть абсолютным (начинаться с «/»). Пустой
	// список допустим (каталоги можно задать позже), но молча
	// несуществующие/относительные пути не сохраняем — предупреждаем.
	for _, p := range paths {
		if !strings.HasPrefix(p, "/") {
			s.log.Warn("settings: путь сканирования не абсолютный", "path", p)
			http.Redirect(w, r, "/settings?sec=scan&lang="+resolveLang(r)+"&scan_err=not_abs#scan", http.StatusSeeOther)
			return
		}
	}

	st := s.getStore()
	if st == nil {
		http.Redirect(w, r, "/settings", http.StatusSeeOther)
		return
	}
	enc, _ := json.Marshal(paths)
	if err := st.SetSetting(r.Context(), scanPathsKey, string(enc), uid); err != nil {
		s.log.Error("settings: save scan paths", "err", err)
		http.Error(w, "save failed", http.StatusInternalServerError)
		return
	}

	// Переключатель «использовать INPX» (чекбокс: отсутствие = выключено).
	useINPX := "0"
	if r.PostFormValue("use_inpx") == "1" {
		useINPX = "1"
	}
	if err := st.SetSetting(r.Context(), scanUseINPXKey, useINPX, uid); err != nil {
		s.log.Warn("settings: save scan use_inpx", "err", err)
	}

	// Переключатель «импортировать изъятые книги» (действует только при INPX).
	importRestricted := "0"
	if r.PostFormValue("import_restricted") == "1" {
		importRestricted = "1"
	}
	if err := st.SetSetting(r.Context(), scanImportRestrictedKey, importRestricted, uid); err != nil {
		s.log.Warn("settings: save scan import_restricted", "err", err)
	}

	// Дублируем в config.json — единый источник настроек для перезапуска.
	s.mu.Lock()
	s.cfg.ScanPaths = paths
	cfgSnap := s.cfg
	s.mu.Unlock()
	if err := config.SaveConfigFile(cfgSnap.ConfigDir, cfgSnap); err != nil {
		s.log.Warn("settings: не удалось сохранить config.json", "err", err)
	}

	s.log.Info("каталоги сканирования сохранены", "count", len(paths))
	http.Redirect(w, r, "/settings?sec=scan&lang="+resolveLang(r)+"#scan", http.StatusSeeOther)
}

// settingsSectionAllowed определяет активный раздел «Настроек» (?sec=),
// проверяя право доступа текущего пользователя. Неизвестный или запрещённый
// раздел заменяется первым доступным (или "general").
func settingsSectionAllowed(groups []NavGroup, want string) string {
	allowed := make(map[string]bool, 8)
	var first string
	for _, g := range groups {
		for _, it := range g.Items {
			allowed[it.Sec] = true
			if first == "" {
				first = it.Sec
			}
		}
	}
	if want != "" && allowed[want] {
		return want
	}
	if first != "" {
		return first
	}
	return "general"
}

// settingsData наполняет данные шаблона раздела «Настроек»:
// активный раздел, сгруппированное меню и содержимое выбранного раздела.
func (s *Server) settingsData(r *http.Request, data map[string]any) {
	u := currentUser(r)
	groups := settingsNav(u, s.cfg.DemoMode)
	sec := settingsSectionAllowed(groups, r.URL.Query().Get("sec"))
	data["Sec"] = sec
	data["NavGroups"] = groups
	if u != nil {
		data["IsAdmin"] = rank(u.Role, u.IsRoot) >= 3
	}

	st := s.getStore()
	if st == nil {
		return
	}
	ctx := r.Context()

	switch sec {
	case "users":
		users, err := st.ListUsers(ctx)
		if err != nil {
			s.log.Warn("settings: list users", "err", err)
		}
		data["Users"] = users
		// Права для отрисовки действий в таблице.
		var actor *store.User
		if u != nil {
			actor = u
			data["CanManage"] = rank(u.Role, u.IsRoot) >= 2 // moderator и выше
			data["IsRealAdmin"] = rank(u.Role, u.IsRoot) >= 3
			data["CurrentUID"] = u.ID
		}
		// Строки с предвычисленными правами (можно ли деактивировать/сбросить
		// пароль/сменить роль/удалить) — чтобы шаблон не дублировал логику.
		var rows []userRowView
		for i := range users {
			t := &users[i]
			var created string
			if stamp, err := time.Parse(time.RFC3339, t.CreatedAt); err == nil {
				created = stamp.Local().Format("02.01.2006 15:04")
			}
			rows = append(rows, userRowView{
				User:      t,
				Created:   created,
				CanManage: !s.protectedDemoUser(t) && canManageUser(actor, t),
				CanRole:   actor != nil && !s.protectedDemoUser(t) && canChangeRole(actor, t),
				CanDelete: actor != nil && !s.protectedDemoUser(t) && canDelete(actor, t),
			})
		}
		data["UserRows"] = rows
		// Код результата предыдущего действия (?users_flash=) — для плашки.
		if f := r.URL.Query().Get("users_flash"); f != "" {
			data["UsersFlash"] = f
		}

	case "scan":
		paths, err := loadScanPaths(ctx, st)
		if err != nil {
			s.log.Warn("settings: scan paths", "err", err)
		}
		data["ScanPaths"] = paths
		data["ScanUseINPX"] = loadScanUseINPX(ctx, st)
		// Импорт изъятых книг: галочка активна только при включённом INPX.
		data["ScanImportRestricted"] = loadScanImportRestricted(ctx, st)
		// Код ошибки действия со сканированием (?scan_err=) — для плашки.
		if e := r.URL.Query().Get("scan_err"); e != "" {
			data["ScanErr"] = e
		}
		// Поле, в котором ошибка расписания сканирования, — только из
		// белого списка: значение из адреса не попадает в ключ перевода.
		if f := r.URL.Query().Get("scan_field"); isBackupScheduleField(f) {
			data["ScanScheduleErrField"] = f
		}
		if r.URL.Query().Get("scan_ok") == "1" {
			data["ScanNotice"] = "schedule_saved"
		}
		// Расписание сканирования: само выражение и ближайший запуск по нему.
		schedule := loadScanSchedule(ctx, st)
		data["ScanSchedule"] = schedule
		data["ScanNext"] = ""
		if schedule != "" {
			if sched, err := cron.Parse(schedule); err == nil {
				if next := sched.Next(time.Now()); !next.IsZero() {
					data["ScanNext"] = next.Local().Format("02.01.2006 15:04")
				}
			}
		}
		// Результат «Очистить кеш» (?cache_done=1&cb=…&cc=…).
		if r.URL.Query().Get("cache_done") == "1" {
			data["CacheDone"] = true
			data["CacheBooks"] = itoa64(queryInt64(r, "cb"))
			data["CacheCovers"] = itoa64(queryInt64(r, "cc"))
		}
		if e := r.URL.Query().Get("cache_err"); e != "" {
			data["CacheErr"] = e
		}
		// Размер кеша: показывается рядом с кнопкой очистки, чтобы было
		// видно и до, и после нажатия.
		cs := st.CacheSize()
		data["CacheKnown"] = cs.Known
		data["CacheBytes"] = humanBytes(cs.Bytes)
		data["CacheFiles"] = itoa64(cs.Files)
		data["CacheCovers"] = itoa64(cs.Annotations)

		if sum, ok := loadScanSummary(ctx, st); ok {
			data["ScanStatus"] = "done"
			data["Found"] = sum.Found
			data["Created"] = sum.Created
			data["Updated"] = sum.Updated
			data["Parsed"] = sum.Created + sum.Updated
			if sum.Parsed != nil {
				data["Parsed"] = *sum.Parsed
			}
			data["ScanCancelled"] = sum.Cancelled
			data["Errors"] = sum.ImportErrors
			data["Skipped"] = sum.Skipped
			if t, perr := time.Parse(time.RFC3339, sum.StartedAt); perr == nil {
				data["StartedAt"] = t.Local().Format("02.01.2006 15:04:05")
			} else {
				data["StartedAt"] = sum.StartedAt
			}
			data["Elapsed"] = formatDuration(time.Duration(sum.ElapsedMS) * time.Millisecond)
		}

	case "general":
		// Брендирование: название, подпись, текст главной, логотип и картинка.
		s.brandingData(r, data)

	case "mail":
		s.mailData(r, data, st)

	case "telegram":
		s.telegramSettingsData(r, data, st)
	case "whatsapp":
		data["WhatsAppStatus"] = s.whatsapp.Status()

	case "genres":
		groups, err := st.GenreCatalogue(ctx, true)
		if err != nil {
			s.log.Warn("settings: genres", "err", err)
		}
		data["GenreGroups"] = groups

	case "log":
		// Журнал: уровень и построчный лог запросов, применяются на лету.
		s.logData(r, data)

	case "speech":
		// Озвучка: серверный синтез речи (Silero) и проверка ресурсов.
		s.speechData(r, data, st)

	case "updates":
		// Самообновление доступно и без БД, но раздел доступен только
		// администратору — данные готовим всегда, чтобы показать статус.
		s.updateData(r, data)

	case "backup":
		// Резервное копирование книг: настройки, тома, ход операции.
		s.backupData(r, data, st)
	}
}

// handleClearLibrary очищает каталог книг (опасная зона раздела «Сканирование»).
// Требует подтверждения (confirm=yes).
//
// Очистка 700k+ книг идёт минутами, поэтому выполняется В ФОНЕ: запрос сразу
// возвращает управление, страница показывает плашку прогресса, которую
// опрашивают через GET /settings/clear-status.
func (s *Server) handleClearLibrary(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	back := "/settings?sec=scan&lang=" + resolveLang(r) + "#danger"
	if r.PostFormValue("confirm") != "yes" {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}

	st := s.getStore()
	if st == nil {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}

	// Уже идёт очистка — повторный запуск не нужен.
	if !s.clear.begin(len(clearStageNames)) {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}

	var uid int64
	if u := currentUser(r); u != nil {
		uid = u.ID
	}

	lang := resolveLang(r)
	ctx := s.appContext()
	if !s.GoBackground(func() { s.runClearBg(ctx, uid, lang) }) {
		s.clear.finish(store.ClearResult{}, context.Canceled)
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}
