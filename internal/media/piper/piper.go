// Package piper — клиент HTTP API сервера синтеза речи Piper (piper1-gpl).
//
// Сервер синтеза живёт отдельно (контейнер piper в Compose или свой), EOPDS
// обращается к нему по HTTP: /health, /voices, /info, /synthesize. Клиент
// ничего не знает о внутренностях сервера, ограничивает время ожидания и
// размер ответа, а из WAV достаёт длительность — она нужна для замера
// «время синтеза / длительность речи».
package piper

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
	"sort"
	"strings"
	"time"
)

// Ограничения по умолчанию: короткий запрос не должен вешать сервер.
const (
	defaultTimeout    = 30 * time.Second
	defaultMaxAudio   = 16 << 20 // 16 МиБ — с запасом на минуту речи
	defaultMaxText    = 4000     // символов в одном запросе синтеза
	defaultMaxJSON    = 1 << 20  // 1 МиБ на ответы /voices и /info
	healthTimeout     = 5 * time.Second
	errorBodyReadMax  = 512
	healthExpectValue = "healthy"
)

// ErrBadURL — адрес сервера не задан или не http/https.
var ErrBadURL = errors.New("piper: недопустимый адрес сервера")

// ErrTooLarge — ответ сервера больше допустимого.
var ErrTooLarge = errors.New("piper: ответ сервера слишком большой")

// ErrBadAudio — ответ не похож на WAV-файл.
var ErrBadAudio = errors.New("piper: ответ не является WAV-файлом")

// ErrEmptyText — пустой текст для синтеза.
var ErrEmptyText = errors.New("piper: пустой текст")

// ErrTooLong — текст длиннее допустимого.
var ErrTooLong = errors.New("piper: слишком длинный текст")

// Client — клиент сервера Piper.
type Client struct {
	// BaseURL — адрес сервера, например http://piper:5000 (без косой в конце).
	BaseURL string
	// HTTP — клиент для синтеза (таймаут по умолчанию 30 с).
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

// Health проверяет доступность сервера (GET /health).
func (c *Client) Health(ctx context.Context) error {
	base, err := c.base()
	if err != nil {
		return err
	}
	hctx, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(hctx, http.MethodGet, base+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, defaultMaxJSON))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return statusError(resp.StatusCode, body)
	}
	var out struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &out); err == nil && out.Status != "" && out.Status != healthExpectValue {
		return fmt.Errorf("piper: сервер сообщает состояние %q", out.Status)
	}
	return nil
}

// Voice — голос, установленный на сервере Piper.
type Voice struct {
	ID          string `json:"id"`
	Language    string `json:"language"`    // код языка, если известен (ru-RU, ru)
	Quality     string `json:"quality"`     // low, medium, high (если указано)
	SampleRate  int    `json:"sample_rate"` // Гц
	NumSpeakers int    `json:"num_speakers"`
}

// Voices возвращает установленные голоса (GET /voices), отсортированные по id.
func (c *Client) Voices(ctx context.Context) ([]Voice, error) {
	base, err := c.base()
	if err != nil {
		return nil, err
	}
	body, err := c.getJSON(ctx, base+"/voices")
	if err != nil {
		return nil, err
	}
	// Ответ: {"<id>": {конфиг голоса}}. Поля конфига читаем мягко: сервер
	// разных версий кладёт language/audio в разных местах.
	var raw map[string]map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("piper: /voices: %w", err)
	}
	voices := make([]Voice, 0, len(raw))
	for id, cfg := range raw {
		v := Voice{ID: id}
		v.SampleRate = intField(cfg, "audio", "sample_rate")
		v.Quality = stringField(cfg, "audio", "quality")
		v.NumSpeakers = intField(cfg, "num_speakers")
		v.Language = languageOf(cfg)
		voices = append(voices, v)
	}
	sort.Slice(voices, func(i, j int) bool { return voices[i].ID < voices[j].ID })
	return voices, nil
}

// Info — сведения о текущем (загруженном по умолчанию) голосе сервера.
type Info struct {
	Name        string  `json:"name"`
	Language    string  `json:"language"`
	NumSpeakers int     `json:"num_speakers"`
	LengthScale float64 `json:"length_scale"`
	SampleRate  int     `json:"sample_rate"`
}

// Info запрашивает /info: имя голоса по умолчанию и его настройки.
func (c *Client) Info(ctx context.Context) (Info, error) {
	base, err := c.base()
	if err != nil {
		return Info{}, err
	}
	body, err := c.getJSON(ctx, base+"/info")
	if err != nil {
		return Info{}, err
	}
	var raw struct {
		Voice struct {
			Name        string `json:"name"`
			Language    string `json:"language"`
			NumSpeakers int    `json:"num_speakers"`
			Defaults    struct {
				LengthScale float64 `json:"length_scale"`
			} `json:"defaults"`
		} `json:"voice"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return Info{}, fmt.Errorf("piper: /info: %w", err)
	}
	return Info{
		Name:        raw.Voice.Name,
		Language:    raw.Voice.Language,
		NumSpeakers: raw.Voice.NumSpeakers,
		LengthScale: raw.Voice.Defaults.LengthScale,
	}, nil
}

// SynthRequest — запрос на синтез.
type SynthRequest struct {
	Text        string
	Voice       string  // пусто — голос сервера по умолчанию
	LengthScale float64 // 0 — значение голоса; больше 1 — медленнее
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

// Synthesize просит сервер озвучить текст и возвращает WAV (POST /synthesize).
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
	payload := map[string]any{"text": text}
	if v := strings.TrimSpace(in.Voice); v != "" {
		payload["voice"] = v
	}
	if in.LengthScale > 0 {
		payload["length_scale"] = in.LengthScale
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return SynthResult{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/synthesize", bytes.NewReader(body))
	if err != nil {
		return SynthResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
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
		return SynthResult{}, statusError(resp.StatusCode, audio)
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

func (c *Client) getJSON(ctx context.Context, target string) ([]byte, error) {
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

// statusError — ошибка с кодом ответа и коротким куском тела (в HTML-страницу
// Piper не отдаёт, поэтому тело безопасно показать в журнале и подсказке).
func statusError(code int, body []byte) error {
	snippet := strings.TrimSpace(string(body))
	if len(snippet) > errorBodyReadMax {
		snippet = snippet[:errorBodyReadMax]
	}
	if snippet == "" {
		return fmt.Errorf("piper: HTTP %d", code)
	}
	return fmt.Errorf("piper: HTTP %d: %s", code, snippet)
}

// intField достаёт целое по цепочке ключей из конфига голоса
// (например, "audio", "sample_rate"). Нет ключа или не число — ноль.
func intField(cfg map[string]any, path ...string) int {
	var cur any = cfg
	for _, key := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return 0
		}
		cur, ok = m[key]
		if !ok {
			return 0
		}
	}
	switch v := cur.(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

// stringField читает строку по пути в конфиге голоса (пусто — нет значения).
func stringField(cfg map[string]any, path ...string) string {
	var cur any = cfg
	for _, key := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur, ok = m[key]
		if !ok {
			return ""
		}
	}
	text, _ := cur.(string)
	return strings.TrimSpace(text)
}

// languageOf пытается достать код языка голоса из его конфига: piper кладёт
// {"language": {"code": "ru_RU"}} (piper-voices), но в старых конфигах языка
// нет вовсе — тогда пусто, и язык считаем неизвестным.
func languageOf(cfg map[string]any) string {
	lang, ok := cfg["language"].(map[string]any)
	if !ok {
		return ""
	}
	code, _ := lang["code"].(string)
	if code == "" {
		code, _ = lang["name"].(string)
	}
	return code
}
