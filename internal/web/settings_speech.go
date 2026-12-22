package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/iAHTOH/eopds/internal/media/silero"
	"github.com/iAHTOH/eopds/internal/platform/resources"
	"github.com/iAHTOH/eopds/internal/store"
)

// Ключ настройки серверного синтеза речи (JSON). Значение прежнее,
// speech.piper: настройки, сохранённые до перехода на Silero, читаются как есть.
const speechSettingsKey = "speech.piper"

// Пределы полей настроек озвучки.
const (
	speechURLLimit  = 512   // символов в адресе сервера
	speechVoiceMax  = 128   // символов в имени голоса
	speechTailLimit = 24000 // символов тела запроса (страховка от мусора)
	// speechVoicesTimeout — сколько ждём список голосов при открытии формы.
	speechVoicesTimeout = 2 * time.Second
)

// SpeechSettings — настройки серверного синтеза речи (Silero).
//
// Enabled — серверный голос предлагается читателям как вариант озвучки;
// URL — адрес HTTP API Silero; Voice — голос (пусто — первый голос сервера).
// LengthScale остался от Piper и не используется: Silero темп речи не меняет,
// скорость чтения задаётся в плеере (playbackRate).
type SpeechSettings struct {
	Enabled     bool    `json:"enabled"`
	URL         string  `json:"url"`
	Voice       string  `json:"voice"`
	LengthScale float64 `json:"length_scale,omitempty"`
}

// loadSpeechSettings читает настройки озвучки из БД. При отсутствии или
// повреждении значения возвращает пустые настройки (озвучка выключена).
func loadSpeechSettings(ctx context.Context, st store.Store) SpeechSettings {
	raw, err := st.GetSetting(ctx, speechSettingsKey)
	if err != nil || raw == "" {
		return SpeechSettings{}
	}
	var v SpeechSettings
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return SpeechSettings{}
	}
	v.URL, _ = silero.NormalizeURL(v.URL)
	v.Voice = strings.TrimSpace(v.Voice)
	return v
}

// valid проверяет поля настроек и возвращает код ошибки ("" — всё верно).
func (v SpeechSettings) valid() string {
	norm, err := silero.NormalizeURL(v.URL)
	if err != nil {
		return "url"
	}
	if len(norm) > speechURLLimit || len(v.Voice) > speechVoiceMax {
		return "too_long"
	}
	if v.Enabled && norm == "" {
		return "no_url"
	}
	return ""
}

// speechVoiceCache — короткий кеш списка голосов сервера синтеза: форма
// настроек, читалка и проверка синтеза не должны каждый раз ходить в /voices.
type speechVoiceCache struct {
	mu    sync.Mutex
	items map[string]speechVoiceItem
}

type speechVoiceItem struct {
	voices []silero.Voice
	at     time.Time
}

// speechVoiceCacheTTL — сколько держим список голосов сервера синтеза.
const speechVoiceCacheTTL = 60 * time.Second

// speechVoicesCached возвращает голоса сервера синтеза, беря их из кеша, если
// список моложе speechVoiceCacheTTL. Недоступный сервер — пустой список.
func (s *Server) speechVoicesCached(ctx context.Context, target string) []silero.Voice {
	if target == "" {
		return nil
	}
	s.speechVoices.mu.Lock()
	item, ok := s.speechVoices.items[target]
	s.speechVoices.mu.Unlock()
	if ok && time.Since(item.at) < speechVoiceCacheTTL {
		return item.voices
	}
	// Короткий таймаут: недоступный сервер не должен задерживать страницу.
	ctx, cancel := context.WithTimeout(ctx, speechVoicesTimeout)
	defer cancel()
	voices, err := silero.New(target).Voices(ctx)
	if err != nil {
		voices = nil
	}
	s.speechVoices.mu.Lock()
	if s.speechVoices.items == nil {
		s.speechVoices.items = map[string]speechVoiceItem{}
	}
	s.speechVoices.items[target] = speechVoiceItem{voices: voices, at: time.Now()}
	s.speechVoices.mu.Unlock()
	return voices
}

// speechResolveVoice проверяет сохранённый голос по списку сервера. Голос,
// которого сервер не знает (например, оставшийся от прежнего Piper), даёт
// пустую строку — «первый голос сервера»: вместо ошибки «Invalid speaker»
// читатель получает звук. Если список получить не удалось, голос остаётся
// как есть: причину покажет сам синтез.
func (s *Server) speechResolveVoice(ctx context.Context, target, voice string) string {
	voice = strings.TrimSpace(voice)
	if voice == "" {
		return ""
	}
	voices := s.speechVoicesCached(ctx, target)
	if len(voices) == 0 {
		return voice
	}
	for _, v := range voices {
		if v.ID == voice {
			return voice
		}
	}
	return ""
}

// speechVoiceOption — вариант списка выбора голоса в форме.
type speechVoiceOption struct {
	ID       string
	Label    string
	Selected bool
}

// speechView — данные формы раздела «Озвучка».
type speechView struct {
	Enabled      bool
	URL          string
	Voice        string
	DefaultURL   string // подсказка поля адреса
	TestTextHint string
	// Voices — установленные в Silero голоса. Пусто, если сервер не ответил:
	// тогда в форме остаётся поле для ручного ввода идентификатора.
	Voices []speechVoiceOption
}

// voiceLabel — подпись голоса в списке: идентификатор и, если известны,
// качество и язык: "ru_RU-irina-medium (medium, ru_RU)".
func voiceLabel(v silero.Voice) string {
	parts := make([]string, 0, 2)
	if v.Quality != "" {
		parts = append(parts, v.Quality)
	}
	if v.Language != "" {
		parts = append(parts, v.Language)
	}
	if len(parts) == 0 {
		return v.ID
	}
	return v.ID + " (" + strings.Join(parts, ", ") + ")"
}

// speechVoiceOptions собирает список выбора голоса: первым — «первый голос
// сервера» (пустое значение), затем голоса сервера. Голос, которого на
// сервере нет, в список не попадает: выбрать его нельзя, а сохранённый
// неизвестный голос даёт ошибку синтеза. Если не выбран ни один из списка,
// выбранным становится первый пункт.
func speechVoiceOptions(voices []silero.Voice, current, defaultLabel string) []speechVoiceOption {
	known := current == ""
	for _, v := range voices {
		if v.ID == current {
			known = true
			break
		}
	}
	if !known {
		current = ""
	}
	opts := []speechVoiceOption{{ID: "", Label: defaultLabel, Selected: current == ""}}
	for _, v := range voices {
		opts = append(opts, speechVoiceOption{ID: v.ID, Label: voiceLabel(v), Selected: v.ID == current})
	}
	return opts
}

// speechData готовит данные раздела «Озвучка» для шаблона.
func (s *Server) speechData(r *http.Request, data map[string]any, st store.Store) {
	set := loadSpeechSettings(r.Context(), st)
	v := speechView{
		Enabled:    set.Enabled,
		URL:        set.URL,
		Voice:      set.Voice,
		DefaultURL: "http://silero:9898",
	}
	// Голоса берём из Silero, чтобы администратор выбирал из списка, а не
	// вводил идентификатор руками. Недоступный сервер не должен задерживать
	// страницу: короткий таймаут, а при неудаче остаётся текстовое поле.
	if set.URL != "" {
		// Список голосов из кеша: страница настроек не должна каждый раз
		// ждать ответа сервера синтеза.
		if voices := s.speechVoicesCached(r.Context(), set.URL); len(voices) > 0 {
			tr := s.i18n.Translator(resolveLang(r))
			// Сохранённый голос, которого сервер не знает (остался от
			// прежнего движка), не показываем выбранным: он даёт ошибку
			// синтеза. Выбранным будет «первый голос сервера».
			v.Voice = s.speechResolveVoice(r.Context(), set.URL, set.Voice)
			v.Voices = speechVoiceOptions(voices, v.Voice, tr("speech.voice_default_option"))
		}
	}
	data["Speech"] = v
	if f := r.URL.Query().Get("speech_flash"); f != "" {
		data["SpeechFlash"] = f
	}
	if e := r.URL.Query().Get("speech_err"); e != "" {
		data["SpeechErr"] = e
	}
}

// speechErrRedirect возвращает в раздел «Озвучка» с кодом ошибки.
func (s *Server) speechErrRedirect(w http.ResponseWriter, r *http.Request, code string) {
	target := "/settings?sec=speech&lang=" + resolveLang(r)
	if code != "" {
		target += "&speech_err=" + code
	} else {
		target += "&speech_flash=saved"
	}
	http.Redirect(w, r, target+"#speech", http.StatusSeeOther)
}

// handleSaveSpeech сохраняет настройки серверного синтеза (POST /settings/speech).
func (s *Server) handleSaveSpeech(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	set := SpeechSettings{
		Enabled: r.PostFormValue("enabled") != "",
		URL:     strings.TrimSpace(r.PostFormValue("url")),
		Voice:   strings.TrimSpace(r.PostFormValue("voice")),
	}
	norm, err := silero.NormalizeURL(set.URL)
	if err != nil {
		s.speechErrRedirect(w, r, "url")
		return
	}
	set.URL = norm
	if code := set.valid(); code != "" {
		s.speechErrRedirect(w, r, code)
		return
	}
	// Голос, которого сервер не знает, не сохраняем: вместо ошибки синтеза
	// в настройках останется «первый голос сервера».
	if set.Voice != "" {
		set.Voice = s.speechResolveVoice(r.Context(), set.URL, set.Voice)
	}

	st := s.getStore()
	if st == nil {
		http.Redirect(w, r, "/settings", http.StatusSeeOther)
		return
	}
	enc, err := json.Marshal(set)
	if err != nil {
		s.log.Error("speech: marshal settings", "err", err)
		http.Error(w, "save failed", http.StatusInternalServerError)
		return
	}
	var uid int64
	if u := currentUser(r); u != nil {
		uid = u.ID
	}
	if err := st.SetSetting(r.Context(), speechSettingsKey, string(enc), uid); err != nil {
		s.log.Error("speech: save settings", "err", err)
		http.Error(w, "save failed", http.StatusInternalServerError)
		return
	}
	s.log.Info("озвучка: настройки сохранены", "enabled", set.Enabled, "url", set.URL, "voice", set.Voice)
	s.speechErrRedirect(w, r, "")
}

// speechServerURL выбирает адрес Silero для проверок: значение из формы (если
// передано и корректно), иначе сохранённое. Второе значение — код ошибки
// адреса.
func (s *Server) speechServerURL(r *http.Request, saved SpeechSettings) (string, string) {
	raw := strings.TrimSpace(r.PostFormValue("url"))
	if raw == "" {
		raw = saved.URL
	}
	if raw == "" {
		return "", "no_url"
	}
	norm, err := silero.NormalizeURL(raw)
	if err != nil {
		return "", "url"
	}
	return norm, ""
}

// speechTestText — фраза для проверки синтеза на языке запроса.
func (s *Server) speechTestText(r *http.Request) string {
	return s.i18n.Translator(resolveLang(r))("speech.test_text")
}

// speechErrorText переводит ошибку клиента Silero в текст на языке запроса.
func (s *Server) speechErrorText(r *http.Request, err error) string {
	tr := s.i18n.Translator(resolveLang(r))
	switch {
	case errors.Is(err, silero.ErrBadURL):
		return tr("speech.err_bad_url")
	case errors.Is(err, silero.ErrEmptyText):
		return tr("speech.err_empty_text")
	case errors.Is(err, silero.ErrTooLong):
		return tr("speech.err_too_long")
	case errors.Is(err, silero.ErrTooLarge):
		return tr("speech.err_too_large")
	case errors.Is(err, silero.ErrBadAudio):
		return tr("speech.err_bad_audio")
	case errors.Is(err, context.DeadlineExceeded):
		return tr("speech.err_timeout")
	}
	var nerr net.Error
	if errors.As(err, &nerr) && nerr.Timeout() {
		return tr("speech.err_timeout")
	}
	// Сеть: отказ соединения, неизвестный хост, нет маршрута.
	if isDialError(err) {
		return tr("speech.err_unreachable")
	}
	return tr("speech.err_failed") + " " + err.Error()
}

// isDialError — ошибка установления соединения (сервер не отвечает вовсе).
func isDialError(err error) bool {
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return opErr.Op == "dial"
	}
	return false
}

// speechRow — строка отчёта проверки: подпись и значение, уже переведённые
// на язык запроса (JS только выводит их в таблицу).
type speechRow struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Note  string `json:"note,omitempty"`
}

// speechCheckView — ответ «Проверить ресурсы».
type speechCheckView struct {
	OK     bool           `json:"ok"`
	Rows   []speechRow    `json:"rows"`
	Voices []silero.Voice `json:"voices,omitempty"`
	Error  string         `json:"error,omitempty"`
}

// speechTestView — ответ «Проверить синтез».
type speechTestView struct {
	OK    bool        `json:"ok"`
	Rows  []speechRow `json:"rows,omitempty"`
	Audio string      `json:"audio,omitempty"` // data URI audio/wav
	Error string      `json:"error,omitempty"`
}

// fmtFloat печатает дробное без лишних нулей (1.5 → "1.5", 2 → "2").
func fmtFloat(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// speechResourceRows описывает ресурсы контейнера (архитектура, ядра, память,
// диск, cgroup) — первая часть отчёта «Проверить ресурсы».
func (s *Server) speechResourceRows(r *http.Request, snap resources.Snapshot) []speechRow {
	tr := s.i18n.Translator(resolveLang(r))
	rows := []speechRow{{Label: tr("speech.row_arch"), Value: snap.Arch}}

	cpuNote := ""
	if snap.CPULimit > 0 {
		cpuNote = tr("speech.row_cpu_quota") + " " + fmtFloat(snap.CPULimit)
	}
	rows = append(rows, speechRow{
		Label: tr("speech.row_cpus"), Value: strconv.Itoa(snap.CPUs), Note: cpuNote,
	})

	if snap.MemTotalBytes > 0 {
		val := humanBytes(snap.MemTotalBytes) + ", " + tr("speech.row_mem_free") + " " + humanBytes(snap.MemAvailableBytes)
		// Источник каждого показателя: хост — /proc/meminfo, контейнер —
		// лимит и занятая память из cgroup.
		note := tr("speech.src_meminfo")
		if snap.MemLimitBytes > 0 {
			note += "; " + tr("speech.src_container") + " " + tr("speech.row_mem_limit") + " " +
				humanBytes(snap.MemLimitBytes) + ", " + tr("speech.row_mem_used") + " " + humanBytes(snap.MemUsedBytes)
		}
		rows = append(rows, speechRow{Label: tr("speech.row_mem"), Value: val, Note: note})
	}

	if snap.DiskTotalBytes > 0 {
		rows = append(rows, speechRow{
			Label: tr("speech.row_disk"),
			Value: humanBytes(snap.DiskFreeBytes) + " " + tr("speech.row_disk_of") + " " + humanBytes(snap.DiskTotalBytes),
			Note:  snap.DiskPath + " (statfs)",
		})
	}

	cg := tr("speech.row_cgroup_none")
	switch snap.CgroupVersion {
	case 2:
		cg = "cgroup v2"
	case 1:
		cg = "cgroup v1"
	}
	rows = append(rows, speechRow{Label: tr("speech.row_cgroup"), Value: cg})
	return rows
}

// speechServerRows описывает доступность Silero, голос по умолчанию и
// установленные голоса — вторая часть отчёта «Проверить ресурсы».
func (s *Server) speechServerRows(r *http.Request, target string, check sileroCheckView) []speechRow {
	tr := s.i18n.Translator(resolveLang(r))
	rows := []speechRow{{Label: tr("speech.row_url"), Value: target}}
	if !check.Reachable {
		rows = append(rows, speechRow{Label: tr("speech.row_state"), Value: tr("speech.row_unreachable"), Note: check.Error})
		return rows
	}
	rows = append(rows, speechRow{Label: tr("speech.row_state"), Value: tr("speech.row_reachable")})
	if check.Info != nil && check.Info.Name != "" {
		note := ""
		if check.Info.Language != "" {
			note = check.Info.Language
		}
		rows = append(rows, speechRow{Label: tr("speech.row_voice_default"), Value: check.Info.Name, Note: note})
	}
	ids := make([]string, 0, len(check.Voices))
	for _, v := range check.Voices {
		ids = append(ids, v.ID)
	}
	voices := strings.Join(ids, ", ")
	if voices == "" {
		voices = tr("speech.voices_none")
	}
	rows = append(rows, speechRow{Label: tr("speech.row_voices"), Value: voices})
	return rows
}

// handleSpeechCheck проверяет ресурсы контейнера и доступность Silero
// (POST /settings/speech/check). Адрес берётся из формы, чтобы можно было
// проверить и до сохранения настроек.
func (s *Server) handleSpeechCheck(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	st := s.getStore()
	saved := SpeechSettings{}
	if st != nil {
		saved = loadSpeechSettings(r.Context(), st)
	}
	target, code := s.speechServerURL(r, saved)

	snap := resources.Collect(s.cfg.ConfigDir)
	rows := s.speechResourceRows(r, snap)

	check := sileroCheckView{URL: target}
	if code != "" {
		check.Error = s.i18n.Translator(resolveLang(r))("speech.err_bad_url")
	} else {
		client := silero.New(target)
		// Недоступный сервер — не 500, а честный ответ «не отвечает»
		// с текстом причины.
		if err := client.Health(r.Context()); err != nil {
			check.Error = s.speechErrorText(r, err)
		} else {
			check.Reachable = true
			if voices, err := client.Voices(r.Context()); err == nil {
				check.Voices = voices
			}
			if info, err := client.Info(r.Context()); err == nil {
				check.Info = &info
			}
		}
	}
	rows = append(rows, s.speechServerRows(r, target, check)...)
	writeJSON(w, http.StatusOK, speechCheckView{
		OK:     true,
		Rows:   rows,
		Voices: check.Voices,
	})
}

// handleSpeechTest синтезирует короткую фразу и возвращает WAV для
// прослушивания вместе с замерами (POST /settings/speech/test).
func (s *Server) handleSpeechTest(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	tr := s.i18n.Translator(resolveLang(r))
	st := s.getStore()
	saved := SpeechSettings{}
	if st != nil {
		saved = loadSpeechSettings(r.Context(), st)
	}
	target, code := s.speechServerURL(r, saved)
	if code != "" {
		writeJSON(w, http.StatusOK, speechTestView{Error: tr("speech.err_bad_url")})
		return
	}

	voice := strings.TrimSpace(r.PostFormValue("voice"))
	if voice == "" {
		voice = saved.Voice
	}
	// Голос из формы или сохранённый мог устареть (остался от прежнего
	// движка): подбираем знакомый серверу, иначе будет ошибка синтеза.
	voice = s.speechResolveVoice(r.Context(), target, voice)

	client := silero.New(target)
	res, err := client.Synthesize(r.Context(), silero.SynthRequest{
		Text:  s.speechTestText(r),
		Voice: voice,
	})
	if err != nil {
		s.log.Warn("озвучка: проверка синтеза", "url", target, "err", err)
		writeJSON(w, http.StatusOK, speechTestView{Error: s.speechErrorText(r, err)})
		return
	}

	rows := []speechRow{
		{Label: tr("speech.row_synth_time"), Value: strconv.FormatInt(res.Elapsed.Milliseconds(), 10) + " " + tr("speech.ms")},
		{Label: tr("speech.row_duration"), Value: fmtFloat(res.Duration.Seconds()) + " " + tr("speech.sec")},
	}
	ratio := res.Ratio()
	if ratio > 0 {
		dir := tr("speech.ratio_slower")
		if ratio <= 1 {
			dir = tr("speech.ratio_faster")
		}
		rows = append(rows, speechRow{
			Label: tr("speech.row_ratio"),
			Value: fmtFloat(ratio) + "×",
			Note:  dir,
		})
	}
	if res.SampleRate > 0 {
		rows = append(rows, speechRow{Label: tr("speech.row_rate"), Value: strconv.Itoa(res.SampleRate) + " " + tr("speech.hz")})
	}
	writeJSON(w, http.StatusOK, speechTestView{
		OK:    true,
		Rows:  rows,
		Audio: "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(res.Audio),
	})
}

// sileroCheckView — результат проверки доступности Silero (внутренний).
type sileroCheckView struct {
	URL       string
	Reachable bool
	Error     string
	Info      *silero.Info
	Voices    []silero.Voice
}
