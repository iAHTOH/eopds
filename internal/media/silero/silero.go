// Package silero — клиент HTTP API сервера синтеза речи Silero
// (navatusein/silero-tts-service, модель Silero TTS v5).
//
// Сервер синтеза живёт отдельно (контейнер silero в Compose или свой), EOPDS
// обращается к нему по HTTP:
//
//	GET  /          — состояние сервиса ({"status":"work"})
//	GET  /voices    — список голосов, по одному идентификатору в строке
//	GET  /settings  — настройки сервиса (язык, частота дискретизации)
//	POST /process   — синтез: form-urlencoded text и voice, ответ audio/wav
//
// Клиент ничего не знает о внутренностях сервера, ограничивает время
// ожидания и размер ответа, а из WAV достаёт длительность — она нужна для
// замера «время синтеза / длительность речи».
package silero

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Ограничения по умолчанию: короткий запрос не должен вешать сервер.
const (
	defaultTimeout   = 60 * time.Second
	defaultMaxAudio  = 32 << 20 // 32 МиБ — с запасом на минуту речи 48 кГц
	defaultMaxText   = 4000     // символов в одном запросе синтеза
	defaultMaxJSON   = 1 << 20  // 1 МиБ на ответы /voices и /settings
	healthTimeout    = 5 * time.Second
	errorBodyReadMax = 512
)

// ErrBadURL — адрес сервера не задан или не http/https.
var ErrBadURL = errors.New("silero: недопустимый адрес сервера")

// ErrTooLarge — ответ сервера больше допустимого.
var ErrTooLarge = errors.New("silero: ответ сервера слишком большой")

// ErrBadAudio — ответ не похож на WAV-файл.
var ErrBadAudio = errors.New("silero: ответ не является WAV-файлом")

// ErrEmptyText — пустой текст для синтеза.
var ErrEmptyText = errors.New("silero: пустой текст")

// ErrTooLong — текст длиннее допустимого.
var ErrTooLong = errors.New("silero: слишком длинный текст")

// ErrNoVoice — на сервере нет ни одного голоса, а голос не задан.
var ErrNoVoice = errors.New("silero: на сервере нет голосов")

// Client — клиент сервера Silero.
type Client struct {
	// BaseURL — адрес сервера, например http://10.16.88.3:5000.
	BaseURL string
	// HTTP — клиент для синтеза (таймаут по умолчанию 60 с).
	HTTP *http.Client
	// MaxAudio — предельный размер WAV-ответа.
	MaxAudio int64
	// MaxText — предельная длина текста в символах.
	MaxText int
}

// New создаёт клиент с разумными ограничениями по умолчанию.
func New(baseURL string) *Client {
	return &Client{
		BaseURL:  baseURL,
		HTTP:     &http.Client{Timeout: defaultTimeout},
		MaxAudio: defaultMaxAudio,
		MaxText:  defaultMaxText,
	}
}

// NormalizeURL приводит адрес сервера к виду «http://host:port» без косой
// черты в конце. Пустая строка допустима (сервер не настроен).
func NormalizeURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", ErrBadURL
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", ErrBadURL
	}
	if u.Host == "" {
		return "", ErrBadURL
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

// Health проверяет доступность сервера (GET /).
func (c *Client) Health(ctx context.Context) error {
	base, err := c.base()
	if err != nil {
		return err
	}
	hctx, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	body, err := c.get(hctx, base+"/")
	if err != nil {
		return err
	}
	var out struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &out); err == nil && out.Status != "" && out.Status != "work" {
		return fmt.Errorf("silero: сервер сообщает состояние %q", out.Status)
	}
	return nil
}

// Voice — голос, доступный на сервере Silero.
type Voice struct {
	ID          string `json:"id"`
	Language    string `json:"language"`    // код языка (ru-RU), если известен
	Quality     string `json:"quality"`     // не используется Silero, оставлено для единого вида
	SampleRate  int    `json:"sample_rate"` // Гц
	NumSpeakers int    `json:"num_speakers"`
}

// Voices возвращает доступные голоса: список идентификаторов из GET /voices
// плюс язык и частоту дискретизации из GET /settings.
func (c *Client) Voices(ctx context.Context) ([]Voice, error) {
	base, err := c.base()
	if err != nil {
		return nil, err
	}
	body, err := c.get(ctx, base+"/voices")
	if err != nil {
		return nil, err
	}
	// Ответ — простой список: по идентификатору в строке. На всякий случай
	// принимаем и JSON-массив строк (другая версия сервиса).
	ids := []string{}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var list []string
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, fmt.Errorf("silero: /voices: %w", err)
		}
		ids = list
	} else {
		for _, line := range strings.Split(string(body), "\n") {
			if id := strings.TrimSpace(line); id != "" {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}

	// Язык и частоту берём из настроек сервиса; недоступность /settings не
	// должна скрывать голоса — тогда просто не заполняем эти поля.
	lang, rate := "", 0
	if raw, err := c.get(ctx, base+"/settings"); err == nil {
		var set struct {
			Language   string `json:"language"`
			SampleRate int    `json:"sample_rate"`
		}
		if json.Unmarshal(raw, &set) == nil {
			lang = languageTag(set.Language)
			rate = set.SampleRate
		}
	}

	voices := make([]Voice, 0, len(ids))
	for _, id := range ids {
		voices = append(voices, Voice{
			ID:          id,
			Language:    lang,
			SampleRate:  rate,
			NumSpeakers: 1,
		})
	}
	return voices, nil
}

// languageTag превращает код языка сервиса (ru, uk) в тег вида ru-RU.
func languageTag(code string) string {
	code = strings.TrimSpace(code)
	switch strings.ToLower(code) {
	case "":
		return ""
	case "ru":
		return "ru-RU"
	case "uk":
		return "uk-UA"
	}
	return code
}

// Info — сведения о голосе по умолчанию (у сервиса Silero его нет, поэтому
// это первый голос списка) и языке сервиса.
type Info struct {
	Name        string  `json:"name"`
	Language    string  `json:"language"`
	NumSpeakers int     `json:"num_speakers"`
	LengthScale float64 `json:"length_scale"`
	SampleRate  int     `json:"sample_rate"`
}

// Info запрашивает список голосов и настройки сервиса.
func (c *Client) Info(ctx context.Context) (Info, error) {
	voices, err := c.Voices(ctx)
	if err != nil {
		return Info{}, err
	}
	if len(voices) == 0 {
		return Info{}, nil
	}
	first := voices[0]
	return Info{
		Name:        first.ID,
		Language:    first.Language,
		NumSpeakers: first.NumSpeakers,
		SampleRate:  first.SampleRate,
	}, nil
}

// SynthRequest — запрос на синтез.
type SynthRequest struct {
	Text  string
	Voice string // пусто — первый голос сервера
}

// SynthResult — готовый WAV и замеры.
type SynthResult struct {
	Audio      []byte
	Elapsed    time.Duration // время ответа сервера (синтез целиком)
	SampleRate int
	Duration   time.Duration // длительность речи в WAV
	Channels   int
	Bits       int
}

// Ratio — отношение времени синтеза к длительности речи (меньше 1 — быстрее
// реального времени; 0, если длительность неизвестна).
func (r SynthResult) Ratio() float64 {
	if r.Duration <= 0 {
		return 0
	}
	return float64(r.Elapsed) / float64(r.Duration)
}

// Synthesize просит сервер озвучить текст и возвращает WAV (POST /process).
//
// Голос обязателен для сервиса Silero: с пустым значением берётся первый
// голос сервера. Если сервер не знает заданный голос (ответ 400 «Invalid
// speaker»), запрос повторяется с первым голосом сервера — так читатель
// получает звук, а не ошибку.
func (c *Client) Synthesize(ctx context.Context, in SynthRequest) (SynthResult, error) {
	base, err := c.base()
	if err != nil {
		return SynthResult{}, err
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return SynthResult{}, ErrEmptyText
	}
	maxText := c.MaxText
	if maxText <= 0 {
		maxText = defaultMaxText
	}
	if len([]rune(text)) > maxText {
		return SynthResult{}, ErrTooLong
	}
	voice := strings.TrimSpace(in.Voice)
	res, err := c.process(ctx, base, text, voice)
	if err != nil && errors.Is(err, errInvalidSpeaker) {
		// Голос незнаком серверу: берём первый из списка и пробуем снова.
		if first, verr := c.defaultVoice(ctx); verr == nil && first != "" && first != voice {
			return c.process(ctx, base, text, first)
		}
	}
	return res, err
}

// errInvalidSpeaker — сервер не знает такой голос (HTTP 400).
var errInvalidSpeaker = errors.New("silero: голос не поддерживается сервером")

// defaultVoice — первый голос сервера (пусто, если список пуст).
func (c *Client) defaultVoice(ctx context.Context) (string, error) {
	voices, err := c.Voices(ctx)
	if err != nil {
		return "", err
	}
	if len(voices) == 0 {
		return "", ErrNoVoice
	}
	return voices[0].ID, nil
}

// process отправляет один запрос синтеза (POST /process). Пустой voice
// означает «первый голос сервера».
func (c *Client) process(ctx context.Context, base, text, voice string) (SynthResult, error) {
	if voice == "" {
		first, err := c.defaultVoice(ctx)
		if err != nil {
			return SynthResult{}, err
		}
		voice = first
	}

	form := url.Values{"voice": {voice}, "text": {text}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/process", strings.NewReader(form.Encode()))
	if err != nil {
		return SynthResult{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "audio/wav")

	start := time.Now()
	resp, err := c.client().Do(req)
	if err != nil {
		return SynthResult{}, err
	}
	defer resp.Body.Close()
	limit := c.MaxAudio
	if limit <= 0 {
		limit = defaultMaxAudio
	}
	audio, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return SynthResult{}, err
	}
	elapsed := time.Since(start)
	if resp.StatusCode != http.StatusOK {
		err := statusError(resp.StatusCode, audio)
		if resp.StatusCode == http.StatusBadRequest && strings.Contains(err.Error(), "Invalid speaker") {
			return SynthResult{}, fmt.Errorf("%w: %v", errInvalidSpeaker, err)
		}
		return SynthResult{}, err
	}
	if int64(len(audio)) > limit {
		return SynthResult{}, ErrTooLarge
	}
	wav, err := ParseWAV(audio)
	if err != nil {
		return SynthResult{}, err
	}
	return SynthResult{
		Audio:      audio,
		Elapsed:    elapsed,
		SampleRate: wav.SampleRate,
		Duration:   wav.Duration,
		Channels:   wav.Channels,
		Bits:       wav.Bits,
	}, nil
}

// WAVInfo — параметры WAV-файла, нужные для замеров.
type WAVInfo struct {
	SampleRate int
	Channels   int
	Bits       int
	DataSize   int
	Duration   time.Duration
}

// ParseWAV читает заголовок RIFF/WAVE и считает длительность по формату
// (PCM или IEEE float). Формат с нестандартным блоком (LIST и т. п.) ищется
// по сигнатурам, поэтому файл разбирается без предположений о порядке чанков.
func ParseWAV(data []byte) (WAVInfo, error) {
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return WAVInfo{}, ErrBadAudio
	}
	var info WAVInfo
	foundFmt, foundData := false, false
	pos := 12
	for pos+8 <= len(data) {
		id := string(data[pos : pos+4])
		size := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		body := pos + 8
		if size < 0 || body+size > len(data) {
			// Обрезанный чанк: берём то, что реально есть в файле.
			size = len(data) - body
		}
		switch id {
		case "fmt ":
			if size < 16 {
				return WAVInfo{}, ErrBadAudio
			}
			info.Channels = int(binary.LittleEndian.Uint16(data[body+2 : body+4]))
			info.SampleRate = int(binary.LittleEndian.Uint32(data[body+4 : body+8]))
			info.Bits = int(binary.LittleEndian.Uint16(data[body+14 : body+16]))
			foundFmt = true
		case "data":
			info.DataSize = size
			foundData = true
		}
		if foundFmt && foundData {
			break
		}
		pos = body + size
		// Чанки выровнены по чётной границе.
		if pos%2 == 1 {
			pos++
		}
	}
	if !foundFmt || !foundData || info.SampleRate <= 0 || info.Channels <= 0 || info.Bits <= 0 {
		return WAVInfo{}, ErrBadAudio
	}
	bytesPerSecond := info.SampleRate * info.Channels * info.Bits / 8
	if bytesPerSecond > 0 {
		seconds := float64(info.DataSize) / float64(bytesPerSecond)
		info.Duration = time.Duration(seconds * float64(time.Second))
	}
	return info, nil
}

// --- служебное ---

func (c *Client) base() (string, error) {
	base, err := NormalizeURL(c.BaseURL)
	if err != nil {
		return "", err
	}
	if base == "" {
		return "", ErrBadURL
	}
	return base, nil
}

func (c *Client) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: defaultTimeout}
}

// get читает ответ GET-запроса целиком с ограничением размера.
func (c *Client) get(ctx context.Context, target string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, defaultMaxJSON+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > defaultMaxJSON {
		return nil, ErrTooLarge
	}
	if resp.StatusCode != http.StatusOK {
		return nil, statusError(resp.StatusCode, body)
	}
	return body, nil
}

// statusError — ошибка с кодом ответа и коротким куском тела: сервис Silero
// отвечает текстом ошибки, его безопасно показать в журнале и подсказке.
func statusError(code int, body []byte) error {
	snippet := strings.TrimSpace(string(body))
	if len(snippet) > errorBodyReadMax {
		snippet = snippet[:errorBodyReadMax]
	}
	if snippet == "" {
		return fmt.Errorf("silero: HTTP %d", code)
	}
	return fmt.Errorf("silero: HTTP %d: %s", code, snippet)
}
