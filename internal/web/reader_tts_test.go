package web

import (
	"context"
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

// enableServerVoice включает серверный голос через админский POST настроек.
func enableServerVoice(t *testing.T, srv *Server, serverURL string) {
	t.Helper()
	csrf, session, csrfCookie := adminSession(t, srv)
	w := doWithCookies(t, srv, http.MethodPost, "/settings/speech", url.Values{
		"enabled": {"1"},
		"url":     {serverURL},
		"voice":   {"aidar"},
	}, map[string]string{csrfHeaderName: csrf}, session, csrfCookie)
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "speech_flash=saved") {
		t.Fatalf("настройки озвучки не сохранились: %d %q", w.Code, w.Header().Get("Location"))
	}
}

// ttsBook создаёт книгу и возвращает её id.
func ttsBook(t *testing.T, st store.Store, restricted bool) int64 {
	t.Helper()
	// Имя файла различает книги: иначе второй импорт обновит первую запись.
	name := "tts.fb2"
	if restricted {
		name = "tts-restricted.fb2"
	}
	book, err := st.ImportBook(context.Background(), store.IngestBook{
		BookPath: "//tts", RelPath: ".", Filename: name, Format: "fb2",
		Title: "TTS Book", Restricted: restricted,
	})
	if err != nil {
		t.Fatal(err)
	}
	return book.BookID
}

// ttsUserSession создаёт обычного пользователя и возвращает его сессию и CSRF-cookie.
func ttsUserSession(t *testing.T, st store.Store, name string) (*http.Cookie, *http.Cookie) {
	t.Helper()
	ctx := context.Background()
	uid, err := st.CreateManagedUser(ctx, name, name+"@example.com", "hash", "reader", false)
	if err != nil {
		t.Fatal(err)
	}
	// Право «Ограничено» по умолчанию включено — снимаем его, чтобы
	// проверить запрет на ограниченные книги.
	if _, err := st.(*store.DBStore).DB().ExecContext(ctx, "UPDATE users SET allow_adult = 0 WHERE id = ?", uid); err != nil {
		t.Fatal(err)
	}
	const sess, tok = "tts-session", "tts-csrf"
	if err := st.CreateSession(ctx, sess, uid, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: sessionCookie, Value: sess},
		&http.Cookie{Name: csrfCookieName, Value: csrfCookieValue(tok, uid)}
}

func TestReaderTTSDisabledByDefault(t *testing.T) {
	srv, st := newTestServer(t)
	bookID := ttsBook(t, st, false)
	csrf, session, csrfCookie := adminSession(t, srv)

	// Без заголовка CSRF синтез отклоняется: это POST-запрос.
	w := doWithCookies(t, srv, http.MethodPost, "/reader/tts", url.Values{
		"book_id": {itoa64(bookID)},
		"text":    {"Проверка"},
	}, nil, session, csrfCookie)
	if w.Code != http.StatusForbidden {
		t.Fatalf("POST без CSRF: код %d", w.Code)
	}

	// Серверный голос не настроен — 503 с кодом disabled.
	w = doWithCookies(t, srv, http.MethodPost, "/reader/tts", url.Values{
		"book_id": {itoa64(bookID)},
		"text":    {"Проверка"},
	}, map[string]string{csrfHeaderName: csrf}, session, csrfCookie)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"disabled"`) {
		t.Fatalf("выключенный серверный голос: %d %s", w.Code, w.Body.String())
	}

	// Список голосов при выключенном голосе отвечает enabled=false.
	w = doWithCookies(t, srv, http.MethodGet, "/reader/tts/voices", nil, nil, session)
	var view ttsVoicesView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil || w.Code != http.StatusOK || view.Enabled {
		t.Fatalf("голоса при выключенном серверном голосе: %d %s (%v)", w.Code, w.Body.String(), err)
	}
}

func TestReaderTTSSynthesize(t *testing.T) {
	srv, st := newTestServer(t)
	fake := fakeSileroServer(t)
	defer fake.Close()
	enableServerVoice(t, srv, fake.URL)
	bookID := ttsBook(t, st, false)
	csrf, session, csrfCookie := adminSession(t, srv)

	post := func(form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		return doWithCookies(t, srv, http.MethodPost, "/reader/tts", form,
			map[string]string{csrfHeaderName: csrf}, session, csrfCookie)
	}

	// Успешный синтез: WAV и заголовки замеров для плеера.
	w := post(url.Values{"book_id": {itoa64(bookID)}, "text": {"Проверка фрагмента"}})
	if w.Code != http.StatusOK {
		t.Fatalf("синтез: код %d: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Content-Type"); got != "audio/wav" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	if w.Header().Get("X-TTS-Elapsed-Ms") == "" || w.Header().Get("X-TTS-Duration-Ms") != "1000" {
		t.Errorf("заголовки замеров: elapsed=%q duration=%q",
			w.Header().Get("X-TTS-Elapsed-Ms"), w.Header().Get("X-TTS-Duration-Ms"))
	}
	if _, err := silero.ParseWAV(w.Body.Bytes()); err != nil {
		t.Errorf("ответ не WAV: %v", err)
	}

	// Ошибки запроса: книга, текст, длина фрагмента.
	if w := post(url.Values{"book_id": {"999999"}, "text": {"Текст"}}); w.Code != http.StatusNotFound {
		t.Errorf("несуществующая книга: код %d", w.Code)
	}
	if w := post(url.Values{"book_id": {itoa64(bookID)}, "text": {"   "}}); w.Code != http.StatusBadRequest {
		t.Errorf("пустой текст: код %d", w.Code)
	}
	if w := post(url.Values{"book_id": {itoa64(bookID)}, "text": {strings.Repeat("я", ttsMaxTextRunes+1)}}); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("длинный фрагмент: код %d", w.Code)
	}

	// Переполнение семафора: все слоты заняты — сразу 429, без ожидания.
	sem := srv.ttsSemaphore()
	for i := 0; i < cap(sem); i++ {
		sem <- struct{}{}
	}
	w = post(url.Values{"book_id": {itoa64(bookID)}, "text": {"Текст"}})
	if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), `"busy"`) {
		t.Errorf("занятый семафор: код %d %s", w.Code, w.Body.String())
	}
	for i := 0; i < cap(sem); i++ {
		<-sem
	}

	// Список голосов: включён, голос из настроек и установленные на сервере.
	w = doWithCookies(t, srv, http.MethodGet, "/reader/tts/voices", nil, nil, session)
	var view ttsVoicesView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatalf("ответ голосов: %v", err)
	}
	if !view.Enabled || view.Voice != "aidar" || len(view.Voices) != 3 || view.Voices[0].ID != "aidar" {
		t.Errorf("список голосов: %+v", view)
	}
}

func TestReaderTTSPermissions(t *testing.T) {
	srv, st := newTestServer(t)
	fake := fakeSileroServer(t)
	defer fake.Close()
	enableServerVoice(t, srv, fake.URL)
	public := ttsBook(t, st, false)
	restricted := ttsBook(t, st, true)

	// Обычный пользователь: обычная книга читается, ограниченная — нет.
	plainSess, plainCSRF := ttsUserSession(t, st, "ttsplain")
	run := func(session, csrfCookie *http.Cookie, bookID int64) *httptest.ResponseRecorder {
		t.Helper()
		return doWithCookies(t, srv, http.MethodPost, "/reader/tts", url.Values{
			"book_id": {itoa64(bookID)},
			"text":    {"Текст фрагмента"},
		}, map[string]string{csrfHeaderName: "tts-csrf"}, session, csrfCookie)
	}
	if w := run(plainSess, plainCSRF, public); w.Code != http.StatusOK {
		t.Errorf("обычная книга для пользователя: код %d: %s", w.Code, w.Body.String())
	}
	if w := run(plainSess, plainCSRF, restricted); w.Code != http.StatusForbidden {
		t.Errorf("ограниченная книга без права: код %d", w.Code)
	}

	// Администратору ограниченные книги доступны.
	adminCSRF, adminSess, adminCSRFCookie := adminSession(t, srv)
	w := doWithCookies(t, srv, http.MethodPost, "/reader/tts", url.Values{
		"book_id": {itoa64(restricted)},
		"text":    {"Текст фрагмента"},
	}, map[string]string{csrfHeaderName: adminCSRF}, adminSess, adminCSRFCookie)
	if w.Code != http.StatusOK {
		t.Errorf("ограниченная книга для администратора: код %d", w.Code)
	}

	// Гость не получает синтез: уходит на страницу входа.
	w = doWithCookies(t, srv, http.MethodPost, "/reader/tts", url.Values{
		"book_id": {itoa64(public)},
		"text":    {"Текст"},
	}, nil)
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/login") {
		t.Errorf("гость: код %d, %q", w.Code, w.Header().Get("Location"))
	}
}

// Недоступный сервер синтеза — 502 с кодом unreachable, а не 500.
func TestReaderTTSUnreachable(t *testing.T) {
	srv, st := newTestServer(t)
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	enableServerVoice(t, srv, deadURL)
	bookID := ttsBook(t, st, false)
	csrf, session, csrfCookie := adminSession(t, srv)

	w := doWithCookies(t, srv, http.MethodPost, "/reader/tts", url.Values{
		"book_id": {itoa64(bookID)},
		"text":    {"Проверка"},
	}, map[string]string{csrfHeaderName: csrf}, session, csrfCookie)
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), `"unreachable"`) {
		t.Fatalf("недоступный Silero: код %d %s", w.Code, w.Body.String())
	}
}

// Темп речи из меню читалки сервер синтеза не применяет: Silero скорость
// не меняет, её задаёт плеер (playbackRate). Запрос при любом rate уходит
// один и тот же: текст и голос.
func TestReaderTTSTempo(t *testing.T) {
	srv, st := newTestServer(t)
	var got []url.Values
	wav := speechWAV(48000, 1)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/voices":
			_, _ = w.Write([]byte("aidar\n"))
		case "/process":
			_ = r.ParseForm()
			got = append(got, url.Values{"text": {r.PostFormValue("text")}, "voice": {r.PostFormValue("voice")}})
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

	for _, rate := range []string{"", "1", "2"} {
		form := url.Values{"book_id": {itoa64(bookID)}, "text": {"Текст " + rate}}
		if rate != "" {
			form.Set("rate", rate)
		}
		w := doWithCookies(t, srv, http.MethodPost, "/reader/tts", form,
			map[string]string{csrfHeaderName: csrf}, session, csrfCookie)
		if w.Code != http.StatusOK {
			t.Fatalf("rate=%q: код %d %s", rate, w.Code, w.Body.String())
		}
	}
	if len(got) != 3 {
		t.Fatalf("запросов к серверу синтеза %d, ожидалось 3", len(got))
	}
	for i, rate := range []string{"", "1", "2"} {
		if got[i].Get("voice") != "aidar" {
			t.Errorf("запрос %d: голос %q, ожидался aidar", i, got[i].Get("voice"))
		}
		if got[i].Get("text") != strings.TrimSpace("Текст "+rate) {
			t.Errorf("запрос %d: текст %q", i, got[i].Get("text"))
		}
	}
}

// Страница читалки отдаёт плееру выбор движка, только когда серверный голос
// включён; плеер получает и CSRF-токен для запросов синтеза.
func TestReaderPageServerVoice(t *testing.T) {
	srv, st := newTestServer(t)
	fake := fakeSileroServer(t)
	defer fake.Close()
	bookID := ttsBook(t, st, false)
	_, session, csrfCookie := adminSession(t, srv)
	page := "/library/book/" + itoa64(bookID) + "/read"

	w := doWithCookies(t, srv, http.MethodGet, page, nil, nil, session, csrfCookie)
	if w.Code != http.StatusOK {
		t.Fatalf("страница читалки: код %d", w.Code)
	}
	if strings.Contains(w.Body.String(), `id="tts-engine"`) || strings.Contains(w.Body.String(), `data-server-voice="1"`) {
		t.Error("при выключенном серверном голосе плеер не должен предлагать движок")
	}
	if !strings.Contains(w.Body.String(), `data-csrf="`) {
		t.Error("в читалке нет CSRF-токена для запросов синтеза")
	}

	enableServerVoice(t, srv, fake.URL)
	w = doWithCookies(t, srv, http.MethodGet, page, nil, nil, session, csrfCookie)
	got := w.Body.String()
	for _, want := range []string{`id="tts-engine"`, `data-server-voice="1"`, `reader-speech.js`} {
		if !strings.Contains(got, want) {
			t.Errorf("в читалке со серверным голосом нет %q", want)
		}
	}
}
