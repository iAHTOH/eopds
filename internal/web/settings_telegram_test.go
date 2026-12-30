package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/comms/telegram"
)

func TestTelegramAdminSettings(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := t.Context()
	const firstToken, secondToken, badToken, envToken = "100:first_fixture", "200:second_fixture", "300:bad_fixture", "400:env_fixture"
	newRecorder := func(name string) *telegramRecorder {
		return &telegramRecorder{name: name, polling: make(chan struct{}), stopped: make(chan struct{})}
	}
	first := newRecorder("first_bot")
	second := newRecorder("second_bot")
	fromEnv := newRecorder("env_bot")
	clients := map[string]*telegramRecorder{
		firstToken: first, secondToken: second, envToken: fromEnv,
		badToken: {usernameErr: &telegram.APIError{Code: http.StatusUnauthorized}},
	}
	srv.newTelegramClient = func(token string) telegramAPI { return clients[token] }
	t.Cleanup(srv.StartTelegram(ctx))
	csrf, session, csrfCookie := adminSession(t, srv)
	const page, action = "/settings?sec=telegram", "/settings/telegram"
	get := func() string {
		t.Helper()
		w := doWithCookies(t, srv, http.MethodGet, page, nil, nil, session)
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("settings page response: %d", w.Code)
		}
		body := w.Body.String()
		for _, secret := range []string{firstToken, secondToken, badToken, envToken} {
			if strings.Contains(body, secret) {
				t.Fatal("settings page exposed a bot token")
			}
		}
		return body
	}
	post := func(form url.Values, flash string) {
		t.Helper()
		w := doWithCookies(t, srv, http.MethodPost, action, form, map[string]string{csrfHeaderName: csrf}, session, csrfCookie)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != page {
			t.Fatalf("settings POST response: %d %q", w.Code, w.Header().Get("Location"))
		}
		for _, c := range w.Result().Cookies() {
			if strings.HasPrefix(c.Name, "flash_telegram_") && c.Value == flash {
				return
			}
		}
		t.Fatalf("missing feedback %q", flash)
	}
	await := func(signal <-chan struct{}, event string) {
		t.Helper()
		select {
		case <-signal:
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %s", event)
		}
	}
	assertStored := func(want string) {
		t.Helper()
		if got, err := storedTelegramToken(ctx, st); err != nil || got != want {
			t.Fatalf("unexpected saved token, err: %v", err)
		}
	}

	if body := get(); !strings.Contains(body, `action="/settings/telegram"`) || !strings.Contains(body, "/newbot") || !strings.Contains(body, "deleteWebhook") {
		t.Fatal("admin settings form or setup guide missing")
	}
	form := url.Values{"token": {firstToken}}
	if w := doWithCookies(t, srv, http.MethodPost, action, form, nil, session); w.Code != http.StatusForbidden {
		t.Fatalf("POST without CSRF returned %d", w.Code)
	}
	moderator, err := st.CreateManagedUser(ctx, "tgmod", "", "hash", "moderator", false)
	if err != nil {
		t.Fatal(err)
	}
	const modSession, modCSRF = "test-moderator-session", "test-moderator-csrf"
	if err := st.CreateSession(ctx, modSession, moderator, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	modCookie := &http.Cookie{Name: sessionCookie, Value: modSession}
	modCSRFCookie := &http.Cookie{Name: csrfCookieName, Value: csrfCookieValue(modCSRF, moderator)}
	if w := doWithCookies(t, srv, http.MethodGet, page, nil, nil, modCookie); strings.Contains(w.Body.String(), `action="/settings/telegram"`) {
		t.Fatal("moderator can see Telegram settings form")
	}
	if w := doWithCookies(t, srv, http.MethodPost, action, form, map[string]string{csrfHeaderName: modCSRF}, modCookie, modCSRFCookie); w.Code != http.StatusForbidden {
		t.Fatalf("moderator POST returned %d", w.Code)
	}
	assertStored("")

	post(form, "telegram.admin.saved")
	await(first.polling, "first bot to start")
	assertStored(firstToken)
	post(url.Values{"token": {badToken}}, "telegram.admin.invalid_token")
	assertStored(firstToken)
	if !strings.Contains(get(), `href="https://t.me/first_bot" target="_blank" rel="noopener noreferrer"`) {
		t.Fatal("bot link in settings did not open a new tab")
	}

	post(url.Values{"token": {secondToken}}, "telegram.admin.saved")
	await(first.stopped, "first bot to stop")
	await(second.polling, "replacement bot to start")
	assertStored(secondToken)

	srv.StopTelegram()
	second = newRecorder("second_bot")
	clients[secondToken] = second
	srv.StartTelegram(ctx)
	await(second.polling, "saved bot to start after restart")
	post(url.Values{"disable": {"1"}}, "telegram.admin.disabled")
	await(second.stopped, "bot to stop after disabling")
	assertStored("")

	srv.StopTelegram()
	if err := st.SetSetting(ctx, telegramTokenKey, secondToken, 0); err != nil {
		t.Fatal(err)
	}
	srv.cfg.TelegramBotToken = envToken
	srv.StartTelegram(ctx)
	await(fromEnv.polling, "environment-configured bot to start")
	if body := get(); strings.Contains(body, `action="/settings/telegram"`) || !strings.Contains(body, "@env_bot") {
		t.Fatal("expected read-only environment-managed bot settings")
	}
	post(url.Values{"disable": {"1"}}, "telegram.admin.env")
	assertStored(secondToken)
}

// На странице Telegram должен быть явный статус бота и тестовое сообщение
// в привязанный к профилю администратора чат.
func TestTelegramSettingsStatusAndTestMessage(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := t.Context()
	const token = "500:status_fixture"
	api := &telegramRecorder{polling: make(chan struct{}), name: "status_bot"}
	srv.newTelegramClient = func(string) telegramAPI { return api }
	t.Cleanup(srv.StartTelegram(ctx))

	csrf, session, csrfCookie := adminSession(t, srv)
	const page, action = "/settings?sec=telegram&lang=ru", "/settings/telegram"
	get := func() string {
		t.Helper()
		w := doWithCookies(t, srv, http.MethodGet, page, nil, nil, session)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: HTTP %d", page, w.Code)
		}
		return w.Body.String()
	}
	post := func(target string, form url.Values) (*http.Response, string) {
		t.Helper()
		w := doWithCookies(t, srv, http.MethodPost, target, form, map[string]string{csrfHeaderName: csrf}, session, csrfCookie)
		if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/settings?sec=telegram") {
			t.Fatalf("POST %s: HTTP %d %q", target, w.Code, w.Header().Get("Location"))
		}
		for _, c := range w.Result().Cookies() {
			if strings.HasPrefix(c.Name, "flash_telegram_") {
				return w.Result(), c.Value
			}
		}
		t.Fatalf("POST %s: нет flash-сообщения", target)
		return w.Result(), ""
	}

	if body := get(); !strings.Contains(body, `data-telegram-state="off"`) || !strings.Contains(body, "Бот отключён") {
		t.Fatal("не показано отключённое состояние бота")
	}

	_, flash := post(action, url.Values{"token": {token}})
	if flash != "telegram.admin.saved" {
		t.Fatalf("flash после сохранения: %q", flash)
	}
	select {
	case <-api.polling:
	case <-time.After(5 * time.Second):
		t.Fatal("бот не запустился")
	}
	body := get()
	if !strings.Contains(body, `data-telegram-state="running"`) || !strings.Contains(body, "Бот работает") ||
		!strings.Contains(body, "токен сохранён в настройках") || !strings.Contains(body, `href="https://t.me/status_bot"`) {
		t.Fatal("не показано, что бот настроен и работает")
	}
	if strings.Contains(body, `name="token"`) || !strings.Contains(body, `name="disable" value="1"`) {
		t.Fatal("при работающем боте должно быть только отключение без поля нового токена")
	}
	if strings.Contains(body, `action="/settings/telegram/test"`) || !strings.Contains(body, "привяжите Telegram в профиле") {
		t.Fatal("без привязки администратора показана кнопка теста или нет подсказки")
	}
	if _, flash := post(action+"/test", url.Values{}); flash != "telegram.test_not_linked" {
		t.Fatalf("flash теста без привязки: %q", flash)
	}
	if len(api.chats) != 0 {
		t.Fatalf("отправлено без привязки: %v", api.chats)
	}

	admin, err := st.GetUserByUsername(ctx, "root")
	if err != nil {
		t.Fatal(err)
	}
	const chatID = int64(4_000_000_099)
	const linkCode = "telegram-test-link"
	if err := st.SaveTelegramLink(ctx, admin.ID, hashToken(linkCode), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := st.ClaimTelegramLink(ctx, chatID, hashToken(linkCode)); err != nil {
		t.Fatal(err)
	}
	body = get()
	if !strings.Contains(body, `action="/settings/telegram/test"`) || !strings.Contains(body, "Отправить тестовое сообщение") {
		t.Fatal("для привязанного администратора нет кнопки тестового сообщения")
	}
	if _, flash := post(action+"/test", url.Values{}); flash != "telegram.test_sent" {
		t.Fatalf("flash тестового сообщения: %q", flash)
	}
	if len(api.chats) != 1 || api.chats[0] != chatID || !strings.Contains(api.text, "EOPDS") {
		t.Fatalf("тестовое сообщение: chats=%v text=%q", api.chats, api.text)
	}

	srv.StopTelegram()
	if body := get(); !strings.Contains(body, `data-telegram-state="pending"`) || !strings.Contains(body, "Токен задан, бот не запущен") ||
		!strings.Contains(body, `name="token"`) {
		t.Fatal("не показано состояние с заданным, но остановленным ботом")
	}
}
