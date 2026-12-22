package web

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/media/piper"
)

// speechWAV собирает корректный PCM WAV 16 бит моно длительностью seconds.
func speechWAV(sampleRate, seconds int) []byte {
	samples := sampleRate * seconds
	dataSize := samples * 2
	buf := make([]byte, 44+dataSize)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataSize))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1) // PCM
	binary.LittleEndian.PutUint16(buf[22:24], 1) // моно
	binary.LittleEndian.PutUint32(buf[24:28], uint32(sampleRate))
	binary.LittleEndian.PutUint32(buf[28:32], uint32(sampleRate*2))
	binary.LittleEndian.PutUint16(buf[32:34], 2)
	binary.LittleEndian.PutUint16(buf[34:36], 16)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataSize))
	return buf
}

// fakePiperServer поднимает заглушку HTTP API Piper.
func fakePiperServer(t *testing.T) *httptest.Server {
	t.Helper()
	wav := speechWAV(22050, 1)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"status":"healthy"}`))
		case "/voices":
			_, _ = w.Write([]byte(`{
				"ru_RU-irina-medium": {"audio": {"sample_rate": 22050, "quality": "medium"}, "num_speakers": 1, "language": {"code": "ru_RU"}}
			}`))
		case "/info":
			_, _ = w.Write([]byte(`{"voice":{"name":"ru_RU-irina-medium","language":"ru","num_speakers":1,"defaults":{"length_scale":1.0}},"last":null}`))
		case "/synthesize":
			if r.Method != http.MethodPost {
				http.Error(w, "method", http.StatusMethodNotAllowed)
				return
			}
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(wav)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestSpeechSettingsSaveAndValidate(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := t.Context()
	csrf, session, csrfCookie := adminSession(t, srv)
	const page, action = "/settings?sec=speech", "/settings/speech"

	// Страница раздела: форма и скрипт проверок на месте.
	w := doWithCookies(t, srv, http.MethodGet, page, nil, nil, session)
	if w.Code != http.StatusOK {
		t.Fatalf("страница озвучки: код %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{`action="/settings/speech"`, `id="speech-check"`, `id="speech-test"`, "/static/js/speech-settings.js"} {
		if !strings.Contains(body, want) {
			t.Errorf("в разделе озвучки нет %q", want)
		}
	}

	// Скрипт раздела отдаётся статикой.
	if w := doWithCookies(t, srv, http.MethodGet, "/static/js/speech-settings.js", nil, nil, session); w.Code != http.StatusOK {
		t.Errorf("скрипт озвучки не отдаётся: код %d", w.Code)
	}

	// Без CSRF — отказ.
	form := url.Values{"url": {"http://piper:5000"}, "enabled": {"1"}}
	if w := doWithCookies(t, srv, http.MethodPost, action, form, nil, session); w.Code != http.StatusForbidden {
		t.Fatalf("POST без CSRF вернул %d", w.Code)
	}

	post := func(form url.Values) string {
		t.Helper()
		w := doWithCookies(t, srv, http.MethodPost, action, form, map[string]string{csrfHeaderName: csrf}, session, csrfCookie)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("POST настроек озвучки: код %d", w.Code)
		}
		loc := w.Header().Get("Location")
		for _, code := range []string{"url", "scale", "no_url"} {
			if strings.Contains(loc, "speech_err="+code) {
				return "err:" + code
			}
		}
		if strings.Contains(loc, "speech_flash=saved") {
			return "saved"
		}
		return loc
	}

	if got := post(url.Values{"url": {"piper:5000"}}); got != "err:url" {
		t.Errorf("некорректный адрес: %q", got)
	}
	if got := post(url.Values{"enabled": {"1"}, "url": {""}}); got != "err:no_url" {
		t.Errorf("включение без адреса: %q", got)
	}
	if got := post(url.Values{"url": {"http://piper:5000"}, "length_scale": {"5"}}); got != "err:scale" {
		t.Errorf("темп речи вне диапазона: %q", got)
	}
	if set := loadSpeechSettings(ctx, st); set.Enabled || set.URL != "" {
		t.Errorf("после ошибок настройки не должны сохраняться: %+v", set)
	}

	// Корректное сохранение: адрес нормализуется, пробелы в голосе обрезаются.
	if got := post(url.Values{
		"enabled":      {"1"},
		"url":          {"  http://piper:5000/  "},
		"voice":        {"  ru_RU-irina-medium "},
		"length_scale": {"1.25"},
	}); got != "saved" {
		t.Fatalf("сохранение настроек: %q", got)
	}
	set := loadSpeechSettings(ctx, st)
	if !set.Enabled || set.URL != "http://piper:5000" || set.Voice != "ru_RU-irina-medium" || set.LengthScale != 1.25 {
		t.Errorf("сохранённые настройки: %+v", set)
	}

	// Страница показывает сохранённые значения.
	w = doWithCookies(t, srv, http.MethodGet, page, nil, nil, session)
	body = w.Body.String()
	if !strings.Contains(body, `value="http://piper:5000"`) || !strings.Contains(body, `value="ru_RU-irina-medium"`) {
		t.Error("страница не показала сохранённые значения озвучки")
	}
}

func TestSpeechCheckResources(t *testing.T) {
	srv, _ := newTestServer(t)
	csrf, session, csrfCookie := adminSession(t, srv)
	fake := fakePiperServer(t)
	defer fake.Close()

	post := func(target string) speechCheckView {
		t.Helper()
		form := url.Values{"url": {target}}
		w := doWithCookies(t, srv, http.MethodPost, "/settings/speech/check", form,
			map[string]string{csrfHeaderName: csrf}, session, csrfCookie)
		if w.Code != http.StatusOK {
			t.Fatalf("проверка ресурсов: код %d", w.Code)
		}
		var out speechCheckView
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("ответ не JSON: %v", err)
		}
		return out
	}

	out := post(fake.URL)
	if !out.OK || out.Error != "" {
		t.Fatalf("проверка ресурсов: %+v", out)
	}
	var labels []string
	for _, row := range out.Rows {
		labels = append(labels, row.Label+": "+row.Value)
	}
	joined := strings.Join(labels, "\n")
	for _, want := range []string{"Architecture:", "CPUs:", "Memory:", "Disk:", "State: available", "Default voice: ru_RU-irina-medium"} {
		if !strings.Contains(joined, want) {
			t.Errorf("в отчёте нет %q\nотчёт:\n%s", want, joined)
		}
	}
	if len(out.Voices) != 1 || out.Voices[0].ID != "ru_RU-irina-medium" {
		t.Errorf("список голосов: %+v", out.Voices)
	}

	// Закрытый порт: сервер не отвечает, но отчёт всё равно приходит.
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	out = post(deadURL)
	if !out.OK {
		t.Fatalf("отчёт о недоступном Piper: %+v", out)
	}
	joined = ""
	for _, row := range out.Rows {
		joined += row.Label + ": " + row.Value + " " + row.Note + "\n"
	}
	if !strings.Contains(joined, "State: no answer") {
		t.Errorf("ожидалось «no answer» для недоступного сервера:\n%s", joined)
	}
	if !strings.Contains(joined, "Piper is unreachable") {
		t.Errorf("нет причины недоступности:\n%s", joined)
	}
}

func TestSpeechTestSynthesis(t *testing.T) {
	srv, _ := newTestServer(t)
	csrf, session, csrfCookie := adminSession(t, srv)
	fake := fakePiperServer(t)
	defer fake.Close()

	post := func(form url.Values) speechTestView {
		t.Helper()
		w := doWithCookies(t, srv, http.MethodPost, "/settings/speech/test", form,
			map[string]string{csrfHeaderName: csrf}, session, csrfCookie)
		if w.Code != http.StatusOK {
			t.Fatalf("проверка синтеза: код %d", w.Code)
		}
		var out speechTestView
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("ответ не JSON: %v", err)
		}
		return out
	}

	out := post(url.Values{"url": {fake.URL}, "voice": {"ru_RU-irina-medium"}})
	if !out.OK || out.Error != "" {
		t.Fatalf("проверка синтеза: %+v", out)
	}
	const prefix = "data:audio/wav;base64,"
	if !strings.HasPrefix(out.Audio, prefix) {
		t.Fatalf("аудио не data URI: %.40q", out.Audio)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(out.Audio, prefix))
	if err != nil {
		t.Fatalf("base64 аудио: %v", err)
	}
	if _, err := piper.ParseWAV(raw); err != nil {
		t.Errorf("вернулся не WAV: %v", err)
	}
	var labels []string
	for _, row := range out.Rows {
		labels = append(labels, row.Label+": "+row.Value)
	}
	joined := strings.Join(labels, "\n")
	for _, want := range []string{"Synthesis time:", "Speech duration: 1 s", "Sample rate: 22050 Hz"} {
		if !strings.Contains(joined, want) {
			t.Errorf("в отчёте синтеза нет %q\nотчёт:\n%s", want, joined)
		}
	}

	// Некорректный темп — ошибка без обращения к серверу.
	out = post(url.Values{"url": {fake.URL}, "length_scale": {"9"}})
	if out.OK || out.Error == "" {
		t.Errorf("ожидалась ошибка темпа речи: %+v", out)
	}
	// Пустой адрес — ошибка.
	out = post(url.Values{"url": {""}})
	if out.OK || out.Error == "" {
		t.Errorf("ожидалась ошибка адреса: %+v", out)
	}
}

func TestSpeechAdminOnly(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := t.Context()
	moderator, err := st.CreateManagedUser(ctx, "spmod", "", "hash", "moderator", false)
	if err != nil {
		t.Fatal(err)
	}
	const modSession, modCSRF = "test-speech-mod", "test-speech-mod-csrf"
	if err := st.CreateSession(ctx, modSession, moderator, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	modCookie := &http.Cookie{Name: sessionCookie, Value: modSession}
	modCSRFCookie := &http.Cookie{Name: csrfCookieName, Value: csrfCookieValue(modCSRF, moderator)}

	w := doWithCookies(t, srv, http.MethodGet, "/settings?sec=speech", nil, nil, modCookie)
	if strings.Contains(w.Body.String(), `action="/settings/speech"`) {
		t.Error("модератор видит форму озвучки")
	}
	w = doWithCookies(t, srv, http.MethodPost, "/settings/speech", url.Values{"url": {"http://piper:5000"}},
		map[string]string{csrfHeaderName: modCSRF}, modCookie, modCSRFCookie)
	if w.Code != http.StatusForbidden {
		t.Errorf("модератор сохранил настройки озвучки: код %d", w.Code)
	}
}

// При доступном Piper голос выбирается из списка установленных голосов,
// а не вводится руками; выбранный голос сохраняется.
func TestSpeechSettingsVoiceList(t *testing.T) {
	srv, st := newTestServer(t)
	fake := fakePiperServer(t)
	defer fake.Close()
	csrf, session, csrfCookie := adminSession(t, srv)
	const page, action = "/settings?sec=speech", "/settings/speech"
	headers := map[string]string{csrfHeaderName: csrf}

	post := func(form url.Values) {
		t.Helper()
		w := doWithCookies(t, srv, http.MethodPost, action, form, headers, session, csrfCookie)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("POST настроек: код %d", w.Code)
		}
		if loc := w.Header().Get("Location"); !strings.Contains(loc, "speech_flash=saved") {
			t.Fatalf("настройки не сохранены: %s", loc)
		}
	}

	post(url.Values{"url": {fake.URL}, "enabled": {"1"}})

	w := doWithCookies(t, srv, http.MethodGet, page, nil, nil, session)
	body := w.Body.String()
	for _, want := range []string{
		`<select name="voice" id="speech-voice">`,
		`<option value="" selected>Server default voice</option>`,
		`ru_RU-irina-medium (medium, ru_RU)`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("в списке голосов нет %q", want)
		}
	}
	if strings.Contains(body, `<input name="voice"`) {
		t.Error("при доступном Piper голос должен выбираться из списка")
	}

	// Голос из списка сохраняется и остаётся выбранным.
	post(url.Values{"url": {fake.URL}, "enabled": {"1"}, "voice": {"ru_RU-irina-medium"}})
	if set := loadSpeechSettings(t.Context(), st); set.Voice != "ru_RU-irina-medium" {
		t.Errorf("сохранённый голос: %+v", set)
	}
	w = doWithCookies(t, srv, http.MethodGet, page, nil, nil, session)
	if !strings.Contains(w.Body.String(), `<option value="ru_RU-irina-medium" selected>`) {
		t.Error("сохранённый голос не отмечен в списке")
	}

	// Piper не отвечает: список недоступен, остаётся поле ручного ввода
	// с сохранённым значением.
	post(url.Values{"url": {"http://127.0.0.1:1"}, "enabled": {"1"}, "voice": {"ru_RU-irina-medium"}})
	w = doWithCookies(t, srv, http.MethodGet, page, nil, nil, session)
	body = w.Body.String()
	if !strings.Contains(body, `<input name="voice" id="speech-voice"`) || !strings.Contains(body, `value="ru_RU-irina-medium"`) {
		t.Error("при недоступном Piper нужно текстовое поле с сохранённым голосом")
	}
}

// Сохранённый голос, которого нет в списке Piper, остаётся вариантом
// в списке: сохранение настроек его не теряет.
func TestSpeechVoiceOptionsKeepsUnknown(t *testing.T) {
	opts := speechVoiceOptions([]piper.Voice{{ID: "ru_RU-irina-medium", Quality: "medium"}}, "ru_RU-natasha-medium", "по умолчанию")
	if len(opts) != 3 {
		t.Fatalf("вариантов %d, ожидалось 3: %+v", len(opts), opts)
	}
	last := opts[len(opts)-1]
	if last.ID != "ru_RU-natasha-medium" || !last.Selected {
		t.Errorf("неизвестный голос должен остаться выбранным: %+v", last)
	}
	if opts[0].ID != "" || opts[0].Selected {
		t.Errorf("первым должен быть голос по умолчанию: %+v", opts[0])
	}
}
