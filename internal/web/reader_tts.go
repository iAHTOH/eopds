package web

// Серверный синтез речи для читалки (этап 2, пункт 2.2 плана).
//
// Браузер не обращается к Silero напрямую: аудио фрагмента выдаёт Go-бэкенд.
// Так адрес движка задаёт только администратор, каждый запрос проверяется
// по правам на книгу, а длина фрагмента, время синтеза, размер ответа и
// число одновременных запросов ограничены на сервере.
//
// POST /reader/tts        — синтезировать фрагмент книги (ответ audio/wav)
// GET  /reader/tts/voices — какие голоса доступны и для какого языка

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/iAHTOH/eopds/internal/media/silero"
	"github.com/iAHTOH/eopds/internal/store"
)

const (
	// ttsMaxTextRunes — предел длины фрагмента: плеер режет текст на куски
	// по 240 символов, запас нужен для длинных слов и знаков препинания.
	ttsMaxTextRunes = 600
	// ttsTimeout — предел ожидания ответа Silero на один фрагмент.
	ttsTimeout = 20 * time.Second
	// ttsMaxParallel — сколько фрагментов можно синтезировать одновременно.
	// Silero считает на CPU: два потока не мешают друг другу, третий уже
	// заметно тормозит воспроизведение.
	ttsMaxParallel = 2
)

// ttsErrorCodes — код ошибки → ключ перевода с понятным текстом.
var ttsErrorCodes = map[string]string{
	"disabled":    "tts.err_disabled",
	"no_book":     "tts.err_no_book",
	"forbidden":   "tts.err_forbidden",
	"bad_text":    "tts.err_bad_text",
	"too_long":    "tts.err_too_long",
	"busy":        "tts.err_busy",
	"timeout":     "tts.err_timeout",
	"unreachable": "tts.err_unreachable",
	"audio":       "tts.err_audio",
	"engine":      "tts.err_engine",
}

// ttsSemaphore возвращает семафор параллельного синтеза.
func (s *Server) ttsSemaphore() chan struct{} {
	s.ttsSemOnce.Do(func() {
		n := s.ttsMaxParallel
		if n <= 0 {
			n = ttsMaxParallel
		}
		s.ttsSem = make(chan struct{}, n)
	})
	return s.ttsSem
}

// ttsFail отвечает ошибкой в JSON: код для плеера и локализованный текст.
func (s *Server) ttsFail(w http.ResponseWriter, r *http.Request, status int, code string) {
	key, ok := ttsErrorCodes[code]
	message := ""
	if ok {
		message = s.tr(r)(key)
	}
	writeJSON(w, status, map[string]string{"error": code, "message": message})
}

// serverVoiceEnabled сообщает, включён ли серверный голос и задан ли адрес
// Silero. Нужно шаблону читалки, чтобы показать выбор движка в меню.
func serverVoiceEnabled(r *http.Request, st store.Store) bool {
	set := loadSpeechSettings(r.Context(), st)
	return set.Enabled && set.URL != ""
}

// ttsClient создаёт клиент Silero по сохранённым настройкам.
// Второе значение — код ошибки для ответа (пусто, если сервер готов).
func (s *Server) ttsClient(r *http.Request) (*silero.Client, SpeechSettings, string, string) {
	st := s.getStore()
	if st == nil {
		return nil, SpeechSettings{}, "disabled", ""
	}
	set := loadSpeechSettings(r.Context(), st)
	if !set.Enabled || set.URL == "" {
		return nil, set, "disabled", ""
	}
	// Голос из профиля читателя важнее общего: если он задан и знаком
	// серверу, синтез идёт им. Иначе остаётся голос из настроек сервера.
	// Сохранённый голос мог остаться от прежнего движка, поэтому оба голоса
	// сверяются со списком сервера: иначе вместо звука была бы ошибка синтеза.
	voice := set.Voice
	if u := currentUser(r); u != nil && u.ReadVoice != "" {
		if own := s.speechResolveVoice(r.Context(), set.URL, u.ReadVoice); own != "" {
			voice = own
		}
	}
	set.Voice = s.speechResolveVoice(r.Context(), set.URL, voice)
	return silero.New(set.URL), set, "", set.URL
}

// handleReaderTTS синтезирует фрагмент книги (POST /reader/tts).
func (s *Server) handleReaderTTS(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u == nil {
		s.ttsFail(w, r, http.StatusUnauthorized, "forbidden")
		return
	}
	client, set, code, _ := s.ttsClient(r)
	if code != "" {
		s.ttsFail(w, r, http.StatusServiceUnavailable, code)
		return
	}

	// Права: онлайн-чтение подчиняется тем же правилам, что и выдача файла.
	st := s.getStore()
	bookID := atoi64(strings.TrimSpace(r.PostFormValue("book_id")))
	book, err := st.GetBook(r.Context(), bookID)
	if err != nil {
		s.ttsFail(w, r, http.StatusNotFound, "no_book")
		return
	}
	if !mayDownloadBook(u, book) {
		s.ttsFail(w, r, http.StatusForbidden, "forbidden")
		return
	}

	text := strings.TrimSpace(r.PostFormValue("text"))
	if text == "" {
		s.ttsFail(w, r, http.StatusBadRequest, "bad_text")
		return
	}
	if len([]rune(text)) > ttsMaxTextRunes {
		s.ttsFail(w, r, http.StatusRequestEntityTooLarge, "too_long")
		return
	}

	// Темп речи из меню читалки сервер не применяет: Silero не меняет
	// скорость синтеза, плеер задаёт её сам (playbackRate).

	// Один запрос — один слот; при переполнении сразу отказываем, чтобы
	// плеер успел переключиться на голос браузера, а не ждал в очереди.
	sem := s.ttsSemaphore()
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	default:
		s.ttsFail(w, r, http.StatusTooManyRequests, "busy")
		return
	}

	// Контекст запроса отменяется при уходе клиента (остановка озвучки,
	// смена позиции) — синтез в Silero прерывается вместе с ним.
	ctx, cancel := context.WithTimeout(r.Context(), ttsTimeout)
	defer cancel()

	res, err := client.Synthesize(ctx, silero.SynthRequest{
		Text:  text,
		Voice: set.Voice,
	})
	if err != nil {
		s.ttsFailByError(w, r, ctx, err)
		return
	}

	h := w.Header()
	h.Set("Content-Type", "audio/wav")
	h.Set("Content-Length", strconv.Itoa(len(res.Audio)))
	// Речь нельзя кэшировать: текст фрагмента зависит от позиции чтения.
	h.Set("Cache-Control", "no-store")
	// Замеры для плеера: по ним он решает, успеет ли догрузить следующий
	// фрагмент к моменту окончания текущего.
	h.Set("X-TTS-Elapsed-Ms", strconv.FormatInt(res.Elapsed.Milliseconds(), 10))
	h.Set("X-TTS-Duration-Ms", strconv.FormatInt(res.Duration.Milliseconds(), 10))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(res.Audio)
}

// ttsFailByError переводит ошибку клиента Silero в код и HTTP-статус.
// Текст ошибки движка в браузер не уходит: он пишется в журнал.
func (s *Server) ttsFailByError(w http.ResponseWriter, r *http.Request, ctx context.Context, err error) {
	s.log.Warn("озвучка: синтез не удался", "path", r.URL.Path, "err", err)
	code := "engine"
	status := http.StatusBadGateway
	var netErr net.Error
	var urlErr *url.Error
	switch {
	case errors.Is(err, silero.ErrEmptyText), errors.Is(err, silero.ErrTooLong):
		code, status = "bad_text", http.StatusBadRequest
	case errors.Is(err, silero.ErrTooLarge), errors.Is(err, silero.ErrBadAudio):
		code = "audio"
	case errors.Is(err, silero.ErrBadURL):
		code = "unreachable"
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
		code, status = "timeout", http.StatusGatewayTimeout
	case errors.As(err, &netErr), errors.As(err, &urlErr):
		code = "unreachable"
	}
	s.ttsFail(w, r, status, code)
}

// ttsVoicesView — ответ /reader/tts/voices.
type ttsVoicesView struct {
	Enabled     bool           `json:"enabled"`
	Voice       string         `json:"voice,omitempty"`
	LengthScale float64        `json:"length_scale,omitempty"`
	Default     string         `json:"default,omitempty"`
	Voices      []silero.Voice `json:"voices,omitempty"`
	Error       string         `json:"error,omitempty"`
	Message     string         `json:"message,omitempty"`
}

// handleReaderTTSVoices сообщает плееру, включён ли серверный голос, какие
// голоса установлены и на каком языке. Только вход, без прав на книгу:
// это не выдача содержимого, а справочник для меню.
func (s *Server) handleReaderTTSVoices(w http.ResponseWriter, r *http.Request) {
	client, set, code, _ := s.ttsClient(r)
	if code != "" {
		writeJSON(w, http.StatusOK, ttsVoicesView{Enabled: false})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	view := ttsVoicesView{Enabled: true, Voice: set.Voice, LengthScale: set.LengthScale}
	if info, err := client.Info(ctx); err == nil {
		view.Default = info.Name
	}
	voices, err := client.Voices(ctx)
	if err != nil {
		view.Error = "unreachable"
		view.Message = s.tr(r)("tts.err_unreachable")
		writeJSON(w, http.StatusOK, view)
		return
	}
	view.Voices = voices
	writeJSON(w, http.StatusOK, view)
}
