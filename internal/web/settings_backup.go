package web

// Резервное копирование книг (раздел «Настройки → Резервное копирование»).
//
// Копии делает internal/service/backup: тома books-NNNN.zip с паспортом
// внутри и books-NNNN.json рядом. Здесь настройки, запуск прогона (в фоне,
// с опросом статуса), проверка целостности, досчёт ключей содержимого и
// расписание: раз в N часов (для суточного интервала — в заданный час).
//
// Всё, что долго (копирование, проверка), выполняется в фоне: страница
// сразу возвращает управление и показывает ход операции, опрашивая
// GET /settings/backup/status.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/iAHTOH/eopds/internal/platform/version"
	"github.com/iAHTOH/eopds/internal/service/backup"
	"github.com/iAHTOH/eopds/internal/service/contentkeys"
	"github.com/iAHTOH/eopds/internal/store"
)

const (
	// backupDirKey — каталог хранения копий (пусто — <config>/bak).
	backupDirKey = "backup.dir"
	// backupPasswordKey — пароль архива (пусто — без шифрования).
	backupPasswordKey = "backup.password"
	// backupVolumeMBKey — предел размера тома в мегабайтах.
	backupVolumeMBKey = "backup.volume_mb"
	// backupIntervalKey — интервал автоматических копий в часах (0 — выкл).
	backupIntervalKey = "backup.interval_hours"
	// backupHourKey — час суток для суточного расписания (0..23).
	backupHourKey = "backup.hour"
	// backupLastKey — итог последнего прогона (JSON).
	backupLastKey = "backup.last"

	// backupDefaultVolumeMB — предел тома по умолчанию (1 ГБ).
	backupDefaultVolumeMB = 1024
	// backupDefaultHour — час суток по умолчанию.
	backupDefaultHour = 4
	// backupPollInterval — как часто страница спрашивает статус (мс), для JS.
	backupPollInterval = 1500
)

// backupSettings — настройки резервного копирования из БД.
type backupSettings struct {
	Dir           string
	Password      string
	VolumeMB      int
	IntervalHours int // 0 — расписание выключено
	Hour          int // час суток для суточного расписания
}

// backupLastRun — итог последнего прогона (для расписания и плашки).
type backupLastRun struct {
	StartedAt    time.Time `json:"started_at"`
	FinishedAt   time.Time `json:"finished_at"`
	BooksCopied  int       `json:"books_copied"`
	BooksSkipped int       `json:"books_skipped"`
	Volumes      int       `json:"volumes"`
	Failures     int       `json:"failures"`
	Error        string    `json:"error,omitempty"`
	Trigger      string    `json:"trigger,omitempty"` // manual | schedule
}

// loadBackupSettings читает настройки резервного копирования из БД.
func loadBackupSettings(ctx context.Context, st store.Store, cfg backupDefaults) backupSettings {
	s := backupSettings{
		Dir:      cfg.Dir,
		VolumeMB: backupDefaultVolumeMB,
		Hour:     backupDefaultHour,
	}
	if st == nil {
		return s
	}
	if raw, err := st.GetSetting(ctx, backupDirKey); err == nil {
		if v := strings.TrimSpace(raw); v != "" {
			s.Dir = v
		}
	}
	if raw, err := st.GetSetting(ctx, backupDirKey); err == nil && strings.TrimSpace(raw) == "" {
		s.Dir = cfg.Dir
	}
	if raw, err := st.GetSetting(ctx, backupPasswordKey); err == nil {
		s.Password = raw
	}
	if raw, err := st.GetSetting(ctx, backupVolumeMBKey); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n > 0 {
			s.VolumeMB = n
		}
	}
	if raw, err := st.GetSetting(ctx, backupIntervalKey); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n >= 0 {
			s.IntervalHours = n
		}
	}
	if raw, err := st.GetSetting(ctx, backupHourKey); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n >= 0 && n < 24 {
			s.Hour = n
		}
	}
	return s
}

// backupDefaults — значения по умолчанию из конфигурации.
type backupDefaults struct{ Dir string }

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
	kind      string // copy | verify | keys
	startedAt time.Time
	done      int
	total     int
	errText   string
	result    *backup.Result
	issues    []backup.VerifyIssue
	keys      *store.ContentKeyStats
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
	b.keys = nil
	return true
}

func (b *backupState) setProgress(done, total int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.done, b.total = done, total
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

func (b *backupState) finishVerify(issues []backup.VerifyIssue, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.running = false
	b.cancel = nil
	b.issues = issues
	if err != nil {
		b.errText = err.Error()
	}
}

func (b *backupState) finishKeys(stats store.ContentKeyStats, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.running = false
	b.cancel = nil
	b.keys = &stats
	if err != nil {
		b.errText = err.Error()
	}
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
	Running   bool                   `json:"running"`
	Kind      string                 `json:"kind"`
	Done      int                    `json:"done"`
	Total     int                    `json:"total"`
	Error     string                 `json:"error,omitempty"`
	Result    *backup.Result         `json:"result,omitempty"`
	Issues    []backup.VerifyIssue   `json:"issues,omitempty"`
	Keys      *store.ContentKeyStats `json:"keys,omitempty"`
	StartedAt string                 `json:"started_at,omitempty"`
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
		Result:  b.result,
		Issues:  b.issues,
		Keys:    b.keys,
	}
	if !b.startedAt.IsZero() {
		v.StartedAt = b.startedAt.Format(time.RFC3339)
	}
	return v
}

// backupVolumeView — строка таблицы томов для шаблона.
type backupVolumeView struct {
	Archive   string
	Created   string
	Books     int
	Size      string
	Encrypted bool
	HasInfo   bool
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

	if flash := r.URL.Query().Get("bk"); flash != "" {
		data["BackupFlash"] = flash
	}

	// Тома копии в каталоге хранения.
	volumes, err := backup.ListVolumes(settings.Dir)
	if err != nil {
		data["BackupListErr"] = err.Error()
	}
	var totalBooks int
	var totalBytes int64
	rows := make([]backupVolumeView, 0, len(volumes))
	for _, v := range volumes {
		totalBooks += v.Info.Books
		totalBytes += v.Info.ArchiveSize
		row := backupVolumeView{
			Archive:   v.Archive,
			Books:     v.Info.Books,
			Encrypted: v.Info.Encrypted,
			HasInfo:   v.HasInfo,
			Size:      humanBytes(v.Info.ArchiveSize),
		}
		if !v.Info.CreatedAt.IsZero() {
			row.Created = v.Info.CreatedAt.Local().Format("02.01.2006 15:04")
		}
		rows = append(rows, row)
	}
	data["BackupVolumes"] = rows
	data["BackupVolumeCount"] = len(volumes)
	data["BackupTotalBooks"] = totalBooks
	data["BackupTotalBytes"] = humanBytes(totalBytes)

	// Книги без ключа содержимого не попадут в копию: показываем счётчик.
	if st != nil {
		if pending, err := st.ContentKeysPending(ctx); err == nil {
			data["BackupPendingKeys"] = pending
		}
	}
	if last, ok := loadBackupLastRun(ctx, st); ok {
		data["BackupLast"] = last
		data["BackupLastAt"] = last.FinishedAt.Local().Format("02.01.2006 15:04")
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
	volumeMB, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("volume_mb")))
	if err != nil || volumeMB <= 0 || volumeMB > 1024*256 {
		volumeMB = backupDefaultVolumeMB
	}
	interval, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("interval_hours")))
	if err != nil || interval < 0 || interval > 24*30 {
		interval = 0
	}
	hour, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("hour")))
	if err != nil || hour < 0 || hour >= 24 {
		hour = backupDefaultHour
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
	set(backupVolumeMBKey, strconv.Itoa(volumeMB))
	set(backupIntervalKey, strconv.Itoa(interval))
	set(backupHourKey, strconv.Itoa(hour))
	if firstErr != nil {
		s.log.Warn("резервное копирование: сохранение настроек", "err", firstErr)
		http.Redirect(w, r, "/settings?sec=backup&lang="+resolveLang(r)+"&bk=failed#backup", http.StatusSeeOther)
		return
	}
	s.log.Info("резервное копирование: настройки сохранены", "каталог", dir, "том_МБ", volumeMB,
		"интервал_ч", interval, "час", hour, "шифрование", password != "")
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
	ctx, cancel := context.WithCancel(context.Background())
	s.backup.mu.Lock()
	s.backup.cancel = cancel
	s.backup.mu.Unlock()

	settings := loadBackupSettings(ctx, st, backupDefaults{Dir: s.cfg.BackupStorage()})
	opts := backup.Options{
		Dir:         settings.Dir,
		Password:    settings.Password,
		Incremental: true,
		VolumeBytes: int64(settings.VolumeMB) << 20,
		AppVersion:  version.Version,
		Instance:    instanceID,
		Now:         time.Now().UTC(),
		OnProgress: func(copied int) {
			s.backup.setProgress(copied, 0)
		},
	}
	started := time.Now()
	go func() {
		defer cancel()
		res, err := backup.Run(ctx, st, opts)
		s.backup.finishCopy(res, err)
		last := backupLastRun{
			StartedAt:    started.UTC(),
			FinishedAt:   time.Now().UTC(),
			BooksCopied:  res.BooksCopied,
			BooksSkipped: res.BooksSkipped,
			Volumes:      len(res.Volumes),
			Failures:     len(res.Failures),
			Trigger:      trigger,
		}
		if err != nil {
			last.Error = err.Error()
			s.log.Warn("резервное копирование", "err", err, "trigger", trigger)
		} else {
			s.log.Info("резервное копирование завершено", "томов", last.Volumes,
				"книг", last.BooksCopied, "пропущено", last.BooksSkipped,
				"ошибок", last.Failures, "trigger", trigger)
		}
		storeBackupLastRun(context.Background(), st, last)
	}()
}

// handleBackupVerify — POST /settings/backup/verify: проверить целостность.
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
	ctx, cancel := context.WithCancel(context.Background())
	s.backup.mu.Lock()
	s.backup.cancel = cancel
	s.backup.mu.Unlock()
	settings := loadBackupSettings(ctx, st, backupDefaults{Dir: s.cfg.BackupStorage()})
	go func() {
		defer cancel()
		issues, err := backup.Verify(ctx, settings.Dir, settings.Password, func(done, total int) {
			s.backup.setProgress(done, total)
		})
		s.backup.finishVerify(issues, err)
		if err != nil {
			s.log.Warn("проверка копии", "err", err)
		} else {
			s.log.Info("проверка копии завершена", "замечаний", len(issues))
		}
	}()
	http.Redirect(w, r, back+"&bk=verify_started", http.StatusSeeOther)
}

// handleBackupKeys — POST /settings/backup/keys: досчитать ключи содержимого
// для книг, у которых их нет (без ключа книга не попадёт в копию).
func (s *Server) handleBackupKeys(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	back := "/settings?sec=backup&lang=" + resolveLang(r) + "#backup"
	if st == nil {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	if !s.backup.begin("keys", nil) {
		http.Redirect(w, r, back+"&bk=busy", http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.backup.mu.Lock()
	s.backup.cancel = cancel
	s.backup.mu.Unlock()
	go func() {
		defer cancel()
		stats, err := contentkeys.Run(ctx, st, contentkeys.Options{
			Batch: 100,
			Pause: 200 * time.Millisecond,
			OnProgress: func(done, total int) {
				s.backup.setProgress(done, total)
			},
		})
		s.backup.finishKeys(stats, err)
		if err != nil {
			s.log.Warn("ключи содержимого", "err", err)
		} else {
			s.log.Info("ключи содержимого", "ключей", stats.Keyed,
				"дубликатов", stats.Duplicates, "без файла", stats.Missing)
		}
	}()
	http.Redirect(w, r, back+"&bk=keys_started", http.StatusSeeOther)
}

// handleBackupStatus — GET /settings/backup/status: состояние операций (JSON).
func (s *Server) handleBackupStatus(w http.ResponseWriter, r *http.Request) {
	v := s.backup.snapshot()
	st := s.getStore()
	// Счётчик книг без ключа и итог прошлого прогона — чтобы страница
	// обновила их без перезагрузки.
	resp := struct {
		backupStatusView
		PendingKeys *int64         `json:"pending_keys,omitempty"`
		Last        *backupLastRun `json:"last,omitempty"`
	}{backupStatusView: v}
	if st != nil {
		if pending, err := st.ContentKeysPending(r.Context()); err == nil {
			resp.PendingKeys = &pending
		}
		if last, ok := loadBackupLastRun(r.Context(), st); ok {
			resp.Last = &last
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// backupDue решает, пора ли делать автоматическую копию:
//   - intervalHours <= 0 — расписание выключено;
//   - прогонов ещё не было — пора (первая копия сразу после включения);
//   - интервал кратен суткам — ждём заданный час суток и полный интервал;
//   - иначе — просто полный интервал с прошлого прогона.
func backupDue(now time.Time, intervalHours, hour int, last time.Time) bool {
	if intervalHours <= 0 {
		return false
	}
	if last.IsZero() {
		return true
	}
	interval := time.Duration(intervalHours) * time.Hour
	if now.Sub(last) < interval {
		return false
	}
	if intervalHours%24 == 0 && now.Hour() != hour {
		return false
	}
	return true
}

// StartBackupSchedule запускает фоновый цикл расписания до отмены ctx.
func (s *Server) StartBackupSchedule(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				s.backup.cancelRunning()
				return
			case <-ticker.C:
				s.backupTick(ctx, time.Now())
			}
		}
	}()
}

// backupTick — один шаг расписания.
func (s *Server) backupTick(ctx context.Context, now time.Time) {
	st := s.getStore()
	if st == nil {
		return
	}
	settings := loadBackupSettings(ctx, st, backupDefaults{Dir: s.cfg.BackupStorage()})
	var last time.Time
	if r, ok := loadBackupLastRun(ctx, st); ok {
		last = r.StartedAt
	}
	if !backupDue(now, settings.IntervalHours, settings.Hour, last) {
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
