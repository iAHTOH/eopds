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

	"github.com/iAHTOH/eopds/internal/media/silero"
	"github.com/iAHTOH/eopds/internal/store"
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

// fakeSileroServer поднимает заглушку HTTP API Silero (silero-tts-service):
// / (состояние), /voices (список строками), /settings (JSON), /process (WAV).
func fakeSileroServer(t *testing.T) *httptest.Server {
	t.Helper()
	wav := speechWAV(48000, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(`{"status":"work"}`))
		case "/voices":
			_, _ = w.Write([]byte("aidar\nbaya\nkseniya\n"))
		case "/settings":
			_, _ = w.Write([]byte(`{"language":"ru","sample_rate":48000,"number_of_threads":12}`))
		case "/process":
			if r.Method != http.MethodPost {
				http.Error(w, "method", http.StatusMethodNotAllowed)
				return
			}
			_ = r.ParseForm()
			if r.PostFormValue("voice") == "" || r.PostFormValue("text") == "" {
				http.Error(w, "Parameters VOICE and INPUT_TEXT are required", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(wav)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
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
	form := url.Values{"url": {"http://silero:5000"}, "enabled": {"1"}}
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

	if got := post(url.Values{"url": {"silero:5000"}}); got != "err:url" {
		t.Errorf("некорректный адрес: %q", got)
	}
	if got := post(url.Values{"enabled": {"1"}, "url": {""}}); got != "err:no_url" {
		t.Errorf("включение без адреса: %q", got)
	}
	if set := loadSpeechSettings(ctx, st); set.Enabled || set.URL != "" {
		t.Errorf("после ошибок настройки не должны сохраняться: %+v", set)
	}

	// Корректное сохранение: адрес нормализуется, пробелы в голосе обрезаются.
	if got := post(url.Values{
		"enabled": {"1"},
		"url":     {"  http://silero:5000/  "},
		"voice":   {"  baya "},
	}); got != "saved" {
		t.Fatalf("сохранение настроек: %q", got)
	}
	set := loadSpeechSettings(ctx, st)
	if !set.Enabled || set.URL != "http://silero:5000" || set.Voice != "baya" {
		t.Errorf("сохранённые настройки: %+v", set)
	}

	// Страница показывает сохранённые значения.
	w = doWithCookies(t, srv, http.MethodGet, page, nil, nil, session)
	body = w.Body.String()
	if !strings.Contains(body, `value="http://silero:5000"`) || !strings.Contains(body, `value="baya"`) {
		t.Error("страница не показала сохранённые значения озвучки")
	}
}

func TestSpeechCheckResources(t *testing.T) {
	srv, _ := newTestServer(t)
	csrf, session, csrfCookie := adminSession(t, srv)
	fake := fakeSileroServer(t)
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
	for _, want := range []string{"Architecture:", "CPUs:", "Memory:", "Disk:", "State: available", "Default voice: aidar"} {
		if !strings.Contains(joined, want) {
			t.Errorf("в отчёте нет %q\nотчёт:\n%s", want, joined)
		}
	}
	if len(out.Voices) != 3 || out.Voices[0].ID != "aidar" {
		t.Errorf("список голосов: %+v", out.Voices)
	}

	// Закрытый порт: сервер не отвечает, но отчёт всё равно приходит.
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	out = post(deadURL)
	if !out.OK {
		t.Fatalf("отчёт о недоступном Silero: %+v", out)
	}
	joined = ""
	for _, row := range out.Rows {
		joined += row.Label + ": " + row.Value + " " + row.Note + "\n"
	}
	if !strings.Contains(joined, "State: no answer") {
		t.Errorf("ожидалось «no answer» для недоступного сервера:\n%s", joined)
	}
	if !strings.Contains(joined, "The speech server is unreachable") {
		t.Errorf("нет причины недоступности:\n%s", joined)
	}
}

func TestSpeechTestSynthesis(t *testing.T) {
	srv, _ := newTestServer(t)
	csrf, session, csrfCookie := adminSession(t, srv)
	fake := fakeSileroServer(t)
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

	out := post(url.Values{"url": {fake.URL}, "voice": {"baya"}})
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
	if _, err := silero.ParseWAV(raw); err != nil {
		t.Errorf("вернулся не WAV: %v", err)
	}
	var labels []string
	for _, row := range out.Rows {
		labels = append(labels, row.Label+": "+row.Value)
	}
	joined := strings.Join(labels, "\n")
	for _, want := range []string{"Synthesis time:", "Speech duration: 1 s", "Sample rate: 48000 Hz"} {
		if !strings.Contains(joined, want) {
			t.Errorf("в отчёте синтеза нет %q\nотчёт:\n%s", want, joined)
		}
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
	w = doWithCookies(t, srv, http.MethodPost, "/settings/speech", url.Values{"url": {"http://silero:5000"}},
		map[string]string{csrfHeaderName: modCSRF}, modCookie, modCSRFCookie)
	if w.Code != http.StatusForbidden {
		t.Errorf("модератор сохранил настройки озвучки: код %d", w.Code)
	}
}

// При доступном Silero голос выбирается из списка установленных голосов,
// а не вводится руками; выбранный голос сохраняется.
func TestSpeechSettingsVoiceList(t *testing.T) {
	srv, st := newTestServer(t)
	fake := fakeSileroServer(t)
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
		`<option value="" selected>First server voice</option>`,
		`aidar (ru-RU)`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("в списке голосов нет %q", want)
		}
	}
	if strings.Contains(body, `<input name="voice"`) {
		t.Error("при доступном Silero голос должен выбираться из списка")
	}

	// Голос из списка сохраняется и остаётся выбранным.
	post(url.Values{"url": {fake.URL}, "enabled": {"1"}, "voice": {"baya"}})
	if set := loadSpeechSettings(t.Context(), st); set.Voice != "baya" {
		t.Errorf("сохранённый голос: %+v", set)
	}
	w = doWithCookies(t, srv, http.MethodGet, page, nil, nil, session)
	if !strings.Contains(w.Body.String(), `<option value="baya" selected>`) {
		t.Error("сохранённый голос не отмечен в списке")
	}

	// Silero не отвечает: список недоступен, остаётся поле ручного ввода
	// с сохранённым значением.
	post(url.Values{"url": {"http://127.0.0.1:1"}, "enabled": {"1"}, "voice": {"baya"}})
	w = doWithCookies(t, srv, http.MethodGet, page, nil, nil, session)
	body = w.Body.String()
	if !strings.Contains(body, `<input name="voice" id="speech-voice"`) || !strings.Contains(body, `value="baya"`) {
		t.Error("при недоступном Silero нужно текстовое поле с сохранённым голосом")
	}
}

// Голос, которого нет на сервере (остался от прежнего движка), не попадает
// в список и не выбирается: выбранным становится «Первый голос сервера».
func TestSpeechVoiceOptionsDropsUnknown(t *testing.T) {
	opts := speechVoiceOptions([]silero.Voice{{ID: "baya", Language: "ru-RU"}}, "ru_RU-dmitri-medium", "Первый голос сервера")
	if len(opts) != 2 {
		t.Fatalf("вариантов %d, ожидалось 2: %+v", len(opts), opts)
	}
	if opts[0].ID != "" || !opts[0].Selected {
		t.Errorf("выбранным должен быть первый голос сервера: %+v", opts[0])
	}
	if opts[1].ID != "baya" || opts[1].Selected {
		t.Errorf("голос сервера не должен быть выбран: %+v", opts[1])
	}
}

// Устаревший сохранённый голос не ломает синтез в читалке: бэкенд сам берёт
// голос, который знает сервер.
func TestReaderTTSStaleVoiceFallsBack(t *testing.T) {
	srv, st := newTestServer(t)
	wav := speechWAV(48000, 1)
	var gotVoice string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/voices":
			_, _ = w.Write([]byte("aidar\nbaya\n"))
		case "/process":
			_ = r.ParseForm()
			gotVoice = r.PostFormValue("voice")
			if gotVoice != "aidar" && gotVoice != "baya" {
				http.Error(w, "Invalid speaker: speaker "+gotVoice+" not supported by this language", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(wav)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fake.Close()
	// В БД остался голос от прежнего движка.
	enableServerVoice(t, srv, fake.URL)
	if err := st.SetSetting(t.Context(), speechSettingsKey,
		`{"enabled":true,"url":"`+fake.URL+`","voice":"ru_RU-dmitri-medium"}`, 1); err != nil {
		t.Fatal(err)
	}
	bookID := ttsBook(t, st, false)
	csrf, session, csrfCookie := adminSession(t, srv)

	w := doWithCookies(t, srv, http.MethodPost, "/reader/tts",
		url.Values{"book_id": {itoa64(bookID)}, "text": {"Текст"}},
		map[string]string{csrfHeaderName: csrf}, session, csrfCookie)
	if w.Code != http.StatusOK {
		t.Fatalf("синтез с устаревшим голосом: код %d %s", w.Code, w.Body.String())
	}
	if gotVoice != "aidar" {
		t.Errorf("голос запроса %q, ожидался первый голос сервера aidar", gotVoice)
	}
}

// Читатель выбирает голос серверного синтеза в профиле; читалка озвучивает
// книгу именно им, а без выбора берёт голос из настроек сервера.
func TestProfileReadVoice(t *testing.T) {
	srv, st := newTestServer(t)
	wav := speechWAV(48000, 1)
	var gotVoice string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/voices":
			_, _ = w.Write([]byte("aidar\nbaya\neugene\n"))
		case "/process":
			_ = r.ParseForm()
			gotVoice = r.PostFormValue("voice")
			if gotVoice == "" {
				http.Error(w, "Parameters VOICE and INPUT_TEXT are required", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(wav)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fake.Close()
	enableServerVoice(t, srv, fake.URL)
	bookID := ttsBook(t, st, false)
	csrf, session, csrfCookie := adminSession(t, srv)

	// Страница профиля показывает список голосов сервера.
	w := doWithCookies(t, srv, http.MethodGet, "/settings/profile", nil, nil, session, csrfCookie)
	if w.Code != http.StatusOK {
		t.Fatalf("страница профиля: код %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{`name="read_voice"`, `value="baya"`, `value="eugene"`} {
		if !strings.Contains(body, want) {
			t.Errorf("в профиле нет %q", want)
		}
	}

	// Без выбора в профиле звучит голос из настроек сервера (aidar).
	synth := func() {
		t.Helper()
		gotVoice = ""
		resp := doWithCookies(t, srv, http.MethodPost, "/reader/tts",
			url.Values{"book_id": {itoa64(bookID)}, "text": {"Текст"}},
			map[string]string{csrfHeaderName: csrf}, session, csrfCookie)
		if resp.Code != http.StatusOK {
			t.Fatalf("синтез: код %d %s", resp.Code, resp.Body.String())
		}
	}
	synth()
	if gotVoice != "aidar" {
		t.Fatalf("голос по умолчанию %q, ожидался aidar", gotVoice)
	}

	// Выбор в профиле сохраняется формой профиля.
	w = doWithCookies(t, srv, http.MethodPost, "/settings/profile", url.Values{
		"display_name": {"Читатель"},
		"read_voice":   {"eugene"},
	}, map[string]string{csrfHeaderName: csrf}, session, csrfCookie)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("сохранение профиля: код %d", w.Code)
	}
	u, err := st.GetUserByUsername(t.Context(), "root")
	if err != nil {
		t.Fatal(err)
	}
	if u.ReadVoice != "eugene" {
		t.Fatalf("сохранённый голос %q, ожидался eugene", u.ReadVoice)
	}
	synth()
	if gotVoice != "eugene" {
		t.Errorf("голос из профиля %q, ожидался eugene", gotVoice)
	}

	// Голос из профиля, которого сервер не знает, не ломает синтез:
	// остаётся голос из настроек сервера.
	if err := st.UpdateProfile(t.Context(), store.ProfileUpdate{
		UserID: u.ID, DisplayName: u.DisplayName, ReadVoice: "ru_RU-dmitri-medium",
	}); err != nil {
		t.Fatal(err)
	}
	synth()
	if gotVoice != "aidar" {
		t.Errorf("при неизвестном голосе %q, ожидался голос сервера aidar", gotVoice)
	}
}
