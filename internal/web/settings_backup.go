package web

// Резервное копирование пользовательских данных (раздел «Настройки →
// Резервное копирование»).
//
// Копию делает internal/service/backup: один файл-архив
// ГГГГММДД-ЧЧММСС.eopds (zip) с пользователями, полками, закладками, оценками, отзывами,
// сообщениями, настройками и прочим, что внесли люди. Книги и результаты
// сканирования библиотеки в копию не входят: они восстанавливаются
// сканированием.
//
// Здесь настройки (каталог, пароль, расписание), запуск копии, проверка
// копий, скачивание и удаление файлов копий, восстановление и расписание.
// Всё долгое выполняется в фоне: страница опрашивает
// GET /settings/backup/status.

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/iAHTOH/eopds/internal/platform/cron"
	"github.com/iAHTOH/eopds/internal/platform/version"
	"github.com/iAHTOH/eopds/internal/service/backup"
	"github.com/iAHTOH/eopds/internal/store"
)

const (
	// backupDirKey — каталог хранения копий (пусто — <config>/bak).
	backupDirKey = "backup.dir"
	// backupPasswordKey — пароль шифрования копий (пусто — без шифрования).
	backupPasswordKey = "backup.password"
	// backupScheduleKey — расписание автоматических копий в формате cron
	// (пять полей: минута час день месяц день недели). Пусто — выключено.
	backupScheduleKey = "backup.schedule"
	// backupLastKey — итог последнего прогона (JSON).
	backupLastKey = "backup.last"

	// backupPollInterval — как часто страница спрашивает статус (мс), для JS.
	backupPollInterval = 1500
)

// backupSettings — настройки резервного копирования из БД.
type backupSettings struct {
	Dir      string
	Password string
	Schedule string // выражение cron; пусто — расписание выключено
}

// backupLastRun — итог последнего прогона (для расписания и плашки).
type backupLastRun struct {
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	Name       string    `json:"name,omitempty"`
	Users      int       `json:"users"`
	Books      int       `json:"books"`
	Rows       int       `json:"rows"`
	Files      int       `json:"files"`
	Size       int64     `json:"size"`
	Error      string    `json:"error,omitempty"`
	Trigger    string    `json:"trigger,omitempty"` // manual | schedule
}

// backupDefaults — значения по умолчанию из конфигурации.
type backupDefaults struct{ Dir string }

// loadBackupSettings читает настройки резервного копирования из БД.
func loadBackupSettings(ctx context.Context, st store.Store, cfg backupDefaults) backupSettings {
	s := backupSettings{Dir: cfg.Dir}
	if st == nil {
		return s
	}
	if raw, err := st.GetSetting(ctx, backupDirKey); err == nil {
		if v := strings.TrimSpace(raw); v != "" {
			s.Dir = v
		}
	}
	if raw, err := st.GetSetting(ctx, backupPasswordKey); err == nil {
		s.Password = raw
	}
	if raw, err := st.GetSetting(ctx, backupScheduleKey); err == nil {
		s.Schedule = strings.TrimSpace(raw)
	}
	return s
}

// loadBackupLastRun возвращает итог последнего прогона (ok=false — не было).
func loadBackupLastRun(ctx context.Context, st store.Store) (backupLastRun, bool) {
	if st == nil {
		return backupLastRun{}, false
	}
	raw, err := st.GetSetting(ctx, backupLastKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return backupLastRun{}, false
	}
	var r backupLastRun
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return backupLastRun{}, false
	}
	return r, true
}

// storeBackupLastRun сохраняет итог прогона (для расписания и плашки).
func storeBackupLastRun(ctx context.Context, st store.Store, r backupLastRun) {
	if st == nil {
		return
	}
	if data, err := json.Marshal(r); err == nil {
		_ = st.SetSetting(ctx, backupLastKey, string(data), 0)
	}
}

// backupState — состояние фоновых операций резервного копирования.
type backupState struct {
	mu        sync.RWMutex
	running   bool
	kind      string // copy | verify | restore
	startedAt time.Time
	done      int
	total     int
	errText   string
	result    *backup.Result
	issues    []backup.Issue
	restored  *backup.RestoreResult
	cancel    context.CancelFunc
}

func newBackupState() *backupState { return &backupState{} }

// begin отмечает запуск операции. false — уже идёт другая.
func (b *backupState) begin(kind string, cancel context.CancelFunc) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.running {
		return false
	}
	b.running = true
	b.kind = kind
	b.startedAt = time.Now()
	b.cancel = cancel
	b.done, b.total = 0, 0
	b.errText = ""
	b.result = nil
	b.issues = nil
	b.restored = nil
	return true
}

func (b *backupState) setProgress(done, total int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.done, b.total = done, total
}

func (b *backupState) setStage(stage string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch stage {
	case "safety":
		b.done, b.total = 1, 3
	case "restore":
		b.done, b.total = 2, 3
	case "files":
		b.done, b.total = 3, 3
	}
}

func (b *backupState) finishCopy(res backup.Result, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.running = false
	b.cancel = nil
	if err != nil {
		b.errText = err.Error()
		return
	}
	r := res
	b.result = &r
}

func (b *backupState) finishVerify(issues []backup.Issue, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.running = false
	b.cancel = nil
	b.issues = slices.Clone(issues)
	if err != nil {
		b.errText = err.Error()
	}
}

func (b *backupState) finishRestore(res backup.RestoreResult, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.running = false
	b.cancel = nil
	if err != nil {
		b.errText = err.Error()
		return
	}
	r := res
	b.restored = &r
}

// dropIssue убирает из итога проверки замечания об удалённом файле: иначе
// страница продолжала бы показывать замечание о копии, которой уже нет.
func (b *backupState) dropIssue(name string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.issues) == 0 {
		return
	}
	kept := make([]backup.Issue, 0, len(b.issues))
	for _, is := range b.issues {
		if is.File != name {
			kept = append(kept, is)
		}
	}
	b.issues = kept
}

// cancelRunning прерывает текущую операцию (например, при выключении).
func (b *backupState) cancelRunning() {
	b.mu.RLock()
	cancel := b.cancel
	b.mu.RUnlock()
	if cancel != nil {
		cancel()
	}
}

// backupStatusView — снимок состояния для страницы и JSON-опроса.
type backupStatusView struct {
	Running   bool                  `json:"running"`
	Kind      string                `json:"kind"`
	Done      int                   `json:"done"`
	Total     int                   `json:"total"`
	Error     string                `json:"error,omitempty"`
	Result    *backup.Result        `json:"result,omitempty"`
	Issues    []backup.Issue        `json:"issues,omitempty"`
	Restored  *backup.RestoreResult `json:"restored,omitempty"`
	StartedAt string                `json:"started_at,omitempty"`
}

func (b *backupState) snapshot() backupStatusView {
	b.mu.RLock()
	defer b.mu.RUnlock()
	v := backupStatusView{
		Running: b.running,
		Kind:    b.kind,
		Done:    b.done,
		Total:   b.total,
		Error:   b.errText,
		Issues:  slices.Clone(b.issues),
	}
	if b.result != nil {
		r := *b.result
		v.Result = &r
	}
	if b.restored != nil {
		r := *b.restored
		v.Restored = &r
	}
	if !b.startedAt.IsZero() {
		v.StartedAt = b.startedAt.Format(time.RFC3339)
	}
	return v
}

// backupCopyView — строка таблицы копий для шаблона.
type backupCopyView struct {
	Name      string // полное имя файла: оно уходит в форму выбранных копий
	Display   string // имя без расширения: его видно в таблице
	Size      string
	Encrypted bool
	Readable  bool
	Err       string
}

// isBackupScheduleField сообщает, годится ли значение как поле ошибки
// расписания (ключ перевода bk.schedule.err.<поле>).
func isBackupScheduleField(f string) bool {
	switch cron.Field(f) {
	case cron.FieldCount, cron.FieldMinute, cron.FieldHour, cron.FieldDay,
		cron.FieldMonth, cron.FieldWeekday, cron.FieldSyntax, cron.FieldNever:
		return true
	}
	return false
}

// backupIssueView — замечание проверки для страницы: имя копии без
// расширения, как и в таблице копий.
type backupIssueView struct {
	File  string
	Level string
	Text  string
}

// backupData наполняет данные шаблона раздела «Резервное копирование».
func (s *Server) backupData(r *http.Request, data map[string]any, st store.Store) {
	ctx := r.Context()
	def := backupDefaults{Dir: s.cfg.BackupStorage()}
	settings := loadBackupSettings(ctx, st, def)
	data["BackupSettings"] = settings
	data["BackupDefaultDir"] = def.Dir
	data["BackupPollMS"] = backupPollInterval
	data["BackupState"] = s.backup.snapshot()

	// Расписание: само выражение и ближайший запуск по нему — чтобы было
	// видно, что выражение понято правильно.
	data["BackupNext"] = ""
	if settings.Schedule != "" {
		if sched, err := cron.Parse(settings.Schedule); err == nil {
			if next := sched.Next(time.Now()); !next.IsZero() {
				data["BackupNext"] = next.Local().Format("02.01.2006 15:04")
			}
		}
	}

	if flash := r.URL.Query().Get("bk"); flash != "" {
		data["BackupFlash"] = flash
	}
	// Поле, в котором ошибка расписания: только из белого списка, чтобы
	// значение из адреса не попадало в ключ перевода как попало.
	if f := r.URL.Query().Get("bkf"); isBackupScheduleField(f) {
		data["BackupScheduleErrField"] = f
	}
	// Итог проверки копий: она в фоне, а результат нужно показать на
	// странице (после перезагрузки он берётся из состояния операции).
	if st := s.backup.snapshot(); st.Kind == "verify" && !st.Running && st.Error == "" {
		data["BackupVerifyDone"] = true
		issues := make([]backupIssueView, 0, len(st.Issues))
		for _, is := range st.Issues {
			issues = append(issues, backupIssueView{
				File:  backup.DisplayName(is.File),
				Level: is.Level,
				Text:  is.Text,
			})
		}
		data["BackupVerifyIssues"] = issues
	}

	copies, err := backup.List(settings.Dir)
	if err != nil {
		data["BackupListErr"] = err.Error()
	}
	var totalBytes int64
	rows := make([]backupCopyView, 0, len(copies))
	for _, c := range copies {
		totalBytes += c.Size
		row := backupCopyView{
			Name:      c.Name,
			Display:   backup.DisplayName(c.Name),
			Encrypted: c.Encrypted,
			Readable:  c.Readable,
			Err:       c.Err,
			Size:      humanBytes(c.Size),
		}
		rows = append(rows, row)
	}
	data["BackupCopies"] = rows
	data["BackupCopyCount"] = len(copies)
	data["BackupTotalBytes"] = humanBytes(totalBytes)
	// Итог восстановления держится в памяти процесса: сессии после него
	// сброшены, и показать плашку сразу некому — она появится после входа.
	if restored := data["BackupState"].(backupStatusView).Restored; restored != nil {
		tr := s.i18n.Translator(resolveLang(r))
		if restored.Safety != "" {
			data["BackupRestoredText"] = printfMsgAny(tr("bk.restore_after"),
				restored.Users, restored.Books, restored.Rows, restored.Safety)
		} else {
			data["BackupRestoredText"] = printfMsgAny(tr("bk.restore_after_nosafety"),
				restored.Users, restored.Books, restored.Rows)
		}
	}
	if last, ok := loadBackupLastRun(ctx, st); ok {
		data["BackupLast"] = last
		data["BackupLastAt"] = last.FinishedAt.Local().Format("02.01.2006 15:04")
		data["BackupLastSize"] = humanBytes(last.Size)
	}
}

// handleSaveBackupSettings — POST /settings/backup/save: сохранить настройки.
func (s *Server) handleSaveBackupSettings(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	back := "/settings?sec=backup&lang=" + resolveLang(r) + "&bk=saved#backup"
	if st == nil {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	def := backupDefaults{Dir: s.cfg.BackupStorage()}

	dir := strings.TrimSpace(r.PostFormValue("dir"))
	if dir == "" {
		dir = def.Dir
	}
	// Расписание: пусто — выключено, иначе выражение cron из пяти полей.
	// Неверное выражение не сохраняем: показываем плашку с указанием
	// поля, в котором ошибка, и оставляем прежние настройки как есть.
	schedule := strings.TrimSpace(r.PostFormValue("schedule"))
	if schedule != "" {
		sched, err := cron.Parse(schedule)
		if err != nil {
			field := cron.FieldSyntax
			if pe, ok := err.(*cron.ParseError); ok {
				field = pe.Field
			}
			s.log.Info("резервное копирование: неверное расписание", "значение", schedule, "err", err)
			http.Redirect(w, r, "/settings?sec=backup&lang="+resolveLang(r)+
				"&bk=schedule_bad&bkf="+string(field)+"#backup", http.StatusSeeOther)
			return
		}
		schedule = sched.String()
	}
	password := r.PostFormValue("password")
	// Пустое поле при уже заданном пароле — «не менять»: иначе случайное
	// сохранение формы снимало бы шифрование.
	if r.PostFormValue("password_clear") == "1" {
		password = ""
	} else if password == "" {
		if prev, err := st.GetSetting(ctx, backupPasswordKey); err == nil {
			password = prev
		}
	}

	var firstErr error
	var uid int64
	if u := currentUser(r); u != nil {
		uid = u.ID
	}
	set := func(key, value string) {
		if err := st.SetSetting(ctx, key, value, uid); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	set(backupDirKey, dir)
	set(backupPasswordKey, password)
	set(backupScheduleKey, schedule)
	if firstErr != nil {
		s.log.Warn("резервное копирование: сохранение настроек", "err", firstErr)
		http.Redirect(w, r, "/settings?sec=backup&lang="+resolveLang(r)+"&bk=failed#backup", http.StatusSeeOther)
		return
	}
	s.log.Info("резервное копирование: настройки сохранены", "каталог", dir,
		"расписание", schedule, "шифрование", password != "")
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// handleBackupRun — POST /settings/backup/run: запустить копирование в фоне.
func (s *Server) handleBackupRun(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	back := "/settings?sec=backup&lang=" + resolveLang(r) + "#backup"
	if st == nil {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	if !s.backup.begin("copy", nil) {
		http.Redirect(w, r, back+"&bk=busy", http.StatusSeeOther)
		return
	}
	trigger := "manual"
	if r.PostFormValue("trigger") == "schedule" {
		trigger = "schedule"
	}
	s.startBackupCopy(st, trigger)
	http.Redirect(w, r, back+"&bk=started", http.StatusSeeOther)
}

// startBackupCopy запускает копирование в фоне. Мьютекс состояния уже
// захвачен вызывающим (begin).
func (s *Server) startBackupCopy(st store.Store, trigger string) {
	ctx, cancel := context.WithCancel(s.appContext())
	s.backup.mu.Lock()
	s.backup.cancel = cancel
	s.backup.mu.Unlock()

	settings := loadBackupSettings(ctx, st, backupDefaults{Dir: s.cfg.BackupStorage()})
	opts := backup.Options{
		Dir:        settings.Dir,
		FilesDir:   s.cfg.ConfigDir,
		Password:   settings.Password,
		AppVersion: version.Version,
		Instance:   instanceID,
		Now:        time.Now().UTC(),
	}
	started := time.Now()
	if !s.GoBackground(func() {
		defer cancel()
		res, err := backup.Create(ctx, st, opts)
		s.backup.finishCopy(res, err)
		last := backupLastRun{
			StartedAt:  started.UTC(),
			FinishedAt: time.Now().UTC(),
			Name:       res.Name,
			Books:      res.Books,
			Rows:       res.Rows,
			Files:      res.Files,
			Size:       res.Size,
			Trigger:    trigger,
		}
		if users, ok := countUsersInCopy(res.Path, settings.Password); ok {
			last.Users = users
		}
		if err != nil {
			last.Error = err.Error()
			s.log.Warn("резервное копирование", "err", err, "trigger", trigger)
		} else {
			s.log.Info("резервное копирование завершено", "файл", last.Name,
				"пользователей", last.Users, "книг", last.Books, "строк", last.Rows,
				"файлов", last.Files, "trigger", trigger)
		}
		summaryCtx, summaryCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer summaryCancel()
		storeBackupLastRun(summaryCtx, st, last)
	}) {
		cancel()
		s.backup.finishCopy(backup.Result{}, context.Canceled)
	}
}

// countUsersInCopy — число пользователей в готовой копии (для отчёта).
func countUsersInCopy(path, password string) (int, bool) {
	if path == "" {
		return 0, false
	}
	data, _, err := backup.Load(path, password)
	if err != nil {
		return 0, false
	}
	for i := range data.Tables {
		if data.Tables[i].Name == "users" {
			return len(data.Tables[i].Rows), true
		}
	}
	return 0, false
}

// handleBackupVerify — POST /settings/backup/verify: проверить копии.
func (s *Server) handleBackupVerify(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	back := "/settings?sec=backup&lang=" + resolveLang(r) + "#backup"
	if st == nil {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	if !s.backup.begin("verify", nil) {
		http.Redirect(w, r, back+"&bk=busy", http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithCancel(s.appContext())
	s.backup.mu.Lock()
	s.backup.cancel = cancel
	s.backup.mu.Unlock()
	settings := loadBackupSettings(ctx, st, backupDefaults{Dir: s.cfg.BackupStorage()})
	if !s.GoBackground(func() {
		defer cancel()
		issues, err := backup.Verify(ctx, settings.Dir, settings.Password, func(done, total int) {
			s.backup.setProgress(done, total)
		})
		s.backup.finishVerify(issues, err)
		if err != nil {
			s.log.Warn("проверка копий", "err", err)
		} else {
			s.log.Info("проверка копий завершена", "замечаний", len(issues))
		}
	}) {
		cancel()
		s.backup.finishVerify(nil, context.Canceled)
		http.Redirect(w, r, back+"&bk=failed", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, back+"&bk=verify_started", http.StatusSeeOther)
}

// handleBackupRestore — POST /settings/backup/restore: восстановить копию.
//
// Операция разрушительная: база пользовательских данных сносится и
// заменяется содержимым копии, все сессии пропадают. Поэтому нужно явное
// подтверждение (confirm=1), а перед сносом делается страховочная копия
// текущего состояния.
func (s *Server) handleBackupRestore(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	back := "/settings?sec=backup&lang=" + resolveLang(r) + "#backup"
	if st == nil {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name == "" {
		http.Redirect(w, r, back+"&bk=restore_no_name", http.StatusSeeOther)
		return
	}
	if r.PostFormValue("confirm") != "1" {
		http.Redirect(w, r, back+"&bk=restore_confirm", http.StatusSeeOther)
		return
	}
	settings := loadBackupSettings(r.Context(), st, backupDefaults{Dir: s.cfg.BackupStorage()})
	path, err := backup.ResolveCopyPath(settings.Dir, name)
	if err != nil {
		http.Redirect(w, r, back+"&bk=restore_no_name", http.StatusSeeOther)
		return
	}
	if !s.backup.begin("restore", nil) {
		http.Redirect(w, r, back+"&bk=busy", http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithCancel(s.appContext())
	s.backup.mu.Lock()
	s.backup.cancel = cancel
	s.backup.mu.Unlock()
	opts := backup.RestoreOptions{
		Path:       path,
		Dir:        settings.Dir,
		FilesDir:   s.cfg.ConfigDir,
		Password:   settings.Password,
		SafetyCopy: true,
		AppVersion: version.Version,
		Instance:   instanceID,
		Now:        time.Now().UTC(),
	}
	if !s.GoBackground(func() {
		defer cancel()
		res, err := backup.Restore(ctx, st, opts, s.backup.setStage)
		s.backup.finishRestore(res, err)
		if err != nil {
			s.log.Warn("восстановление копии", "файл", name, "err", err)
		} else {
			s.log.Info("восстановление копии завершено", "файл", name,
				"пользователей", res.Users, "книг", res.Books, "страховочная", res.Safety)
		}
	}) {
		cancel()
		s.backup.finishRestore(backup.RestoreResult{}, context.Canceled)
		http.Redirect(w, r, back+"&bk=failed", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, back+"&bk=restore_started", http.StatusSeeOther)
}

// backupNamesFrom собирает имена копий из формы (POST, поле name может
// повторяться) или из строки запроса (GET, одно имя).
func backupNamesFrom(r *http.Request) []string {
	var raw []string
	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err == nil {
			raw = r.PostForm["name"]
		}
	} else {
		raw = r.URL.Query()["name"]
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, n := range raw {
		n = strings.TrimSpace(n)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}

// handleBackupDownload — GET /settings/backup/download?name=... и
// POST /settings/backup/download с полем name (одно или несколько): отдать
// файлы копий как вложение. Одна копия уходит своим файлом, несколько —
// одним zip-архивом. Имена проверяются по каталогу хранения: выйти за его
// пределы или скачать посторонний файл нельзя.
func (s *Server) handleBackupDownload(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil {
		http.NotFound(w, r)
		return
	}
	names := backupNamesFrom(r)
	if len(names) == 0 {
		http.Redirect(w, r, "/settings?sec=backup&lang="+resolveLang(r)+"&bk=none_selected#backup-copies", http.StatusSeeOther)
		return
	}
	settings := loadBackupSettings(r.Context(), st, backupDefaults{Dir: s.cfg.BackupStorage()})
	paths := make([]string, 0, len(names))
	for _, name := range names {
		if !backup.IsCopyName(name) {
			http.Error(w, "bad copy name", http.StatusBadRequest)
			return
		}
		path, err := backup.ResolveCopyPath(settings.Dir, name)
		if err != nil {
			http.Error(w, "bad copy name", http.StatusBadRequest)
			return
		}
		if fi, err := os.Stat(path); err != nil || fi.IsDir() {
			http.Error(w, "copy not found", http.StatusNotFound)
			return
		}
		paths = append(paths, path)
	}
	if len(paths) == 1 {
		s.serveBackupCopy(w, paths[0], filepath.Base(paths[0]))
		return
	}
	// Несколько копий — одним архивом: браузер сохраняет один файл, а не
	// десяток вложений, часть из которых он может заблокировать.
	archName := "eopds-copies-" + time.Now().UTC().Format("20060102-150405") + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, archName))
	w.Header().Set("Cache-Control", "no-store")
	zw := zip.NewWriter(w)
	for _, path := range paths {
		if err := addFileToZip(zw, path, filepath.Base(path)); err != nil {
			s.log.Warn("скачивание копий: архив", "файл", path, "err", err)
			break
		}
	}
	if err := zw.Close(); err != nil {
		s.log.Warn("скачивание копий: архив", "err", err)
	}
}

// serveBackupCopy отдаёт один файл копии вложением.
func (s *Server) serveBackupCopy(w http.ResponseWriter, path, name string) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "copy not found", http.StatusNotFound)
			return
		}
		s.log.Warn("скачивание копии", "файл", name, "err", err)
		http.Error(w, "copy unreadable", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		http.Error(w, "copy not found", http.StatusNotFound)
		return
	}
	safe := strings.ReplaceAll(name, `"`, "")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, safe))
	w.Header().Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	w.Header().Set("Cache-Control", "no-store")
	if _, err := io.Copy(w, f); err != nil {
		s.log.Warn("скачивание копии: передача", "файл", name, "err", err)
	}
}

// addFileToZip кладёт файл в архив под заданным именем.
func addFileToZip(zw *zip.Writer, path, name string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	hdr, err := zip.FileInfoHeader(fi)
	if err != nil {
		return err
	}
	hdr.Name = name
	hdr.Method = zip.Deflate
	dst, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, f)
	return err
}

// handleBackupDelete — POST /settings/backup/delete: удалить выбранные
// копии из каталога хранения (в форме может быть несколько полей name).
// Удаляются только файлы копий; во время фоновой операции удаление
// запрещено, чтобы не убрать файл у неё из-под рук.
func (s *Server) handleBackupDelete(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	back := "/settings?sec=backup&lang=" + resolveLang(r)
	if st == nil {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	settings := loadBackupSettings(r.Context(), st, backupDefaults{Dir: s.cfg.BackupStorage()})
	paths := make(map[string]string) // имя копии -> путь
	for _, name := range backupNamesFrom(r) {
		if !backup.IsCopyName(name) {
			continue
		}
		path, err := backup.ResolveCopyPath(settings.Dir, name)
		if err != nil {
			continue
		}
		paths[name] = path
	}
	if len(paths) == 0 {
		http.Redirect(w, r, back+"&bk=delete_no_name#backup-copies", http.StatusSeeOther)
		return
	}
	if r.PostFormValue("confirm") != "1" {
		http.Redirect(w, r, back+"&bk=delete_confirm#backup-copies", http.StatusSeeOther)
		return
	}
	if s.backup.snapshot().Running {
		http.Redirect(w, r, back+"&bk=busy#backup-copies", http.StatusSeeOther)
		return
	}
	deleted, missing, failed := 0, 0, 0
	for name, path := range paths {
		if err := os.Remove(path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				missing++
				continue
			}
			failed++
			s.log.Warn("удаление копии", "файл", name, "err", err)
			continue
		}
		deleted++
		s.backup.dropIssue(name)
		s.log.Info("копия удалена", "файл", name)
	}
	switch {
	case failed > 0:
		http.Redirect(w, r, back+"&bk=delete_failed#backup-copies", http.StatusSeeOther)
	case deleted == 0:
		http.Redirect(w, r, back+"&bk=delete_missing#backup-copies", http.StatusSeeOther)
	default:
		http.Redirect(w, r, back+"&bk=deleted#backup-copies", http.StatusSeeOther)
	}
}

// handleBackupStatus — GET /settings/backup/status: состояние операций (JSON).
func (s *Server) handleBackupStatus(w http.ResponseWriter, r *http.Request) {
	v := s.backup.snapshot()
	st := s.getStore()
	// Итог прошлого прогона — чтобы страница обновила его без перезагрузки.
	resp := struct {
		backupStatusView
		Last *backupLastRun `json:"last,omitempty"`
	}{backupStatusView: v}
	if st != nil {
		if last, ok := loadBackupLastRun(r.Context(), st); ok {
			resp.Last = &last
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// backupDue решает, пора ли делать автоматическую копию: сработал ли
// слот расписания после точки отсчёта base. Точка отсчёта — время
// последнего прогона, а если прогонов ещё не было — время запуска
// процесса: включённое расписание ждёт своего слота, а не делает копию
// сразу. Пропущенные за время простоя слоты не догоняются пачкой:
// срабатывает один раз, потом отсчёт идёт от нового прогона.
func backupDue(now time.Time, sched *cron.Schedule, base time.Time) bool {
	if sched == nil || base.IsZero() {
		return false
	}
	next := sched.Next(base)
	if next.IsZero() {
		return false
	}
	return !next.After(now)
}

// StartSchedules запускает фоновый цикл расписаний до отмены ctx: раз в
// минуту он проверяет расписание резервных копий и расписание сканирования.
// Оба расписания задаются выражением cron в настройках своих разделов.
func (s *Server) StartSchedules(ctx context.Context) {
	s.GoBackground(func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				s.backup.cancelRunning()
				return
			case <-ticker.C:
				now := time.Now()
				s.backupTick(ctx, now)
				s.scanTick(ctx, now)
			}
		}
	})
}

// backupTick — один шаг расписания.
func (s *Server) backupTick(ctx context.Context, now time.Time) {
	st := s.getStore()
	if st == nil {
		return
	}
	settings := loadBackupSettings(ctx, st, backupDefaults{Dir: s.cfg.BackupStorage()})
	if settings.Schedule == "" {
		return
	}
	sched, err := cron.Parse(settings.Schedule)
	if err != nil {
		s.log.Warn("резервное копирование: расписание не разобрано", "значение", settings.Schedule, "err", err)
		return
	}
	// Отсчёт — от последнего прогона, а до первого прогона — от запуска.
	base := s.bootAt
	if r, ok := loadBackupLastRun(ctx, st); ok {
		base = r.StartedAt
	}
	if !backupDue(now, &sched, base) {
		return
	}
	if !s.backup.begin("copy", nil) {
		return // уже идёт другая операция
	}
	s.log.Info("резервное копирование: плановый запуск", "каталог", settings.Dir)
	s.startBackupCopy(st, "schedule")
}

// Ошибка «операция уже идёт» для справки (используется в тестах).
var errBackupBusy = errors.New("резервное копирование уже выполняется")
