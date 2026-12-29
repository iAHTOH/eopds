package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/store"
)

func createTestInvite(t *testing.T, st store.Store) string {
	t.Helper()
	token, hash, err := newResetToken()
	if err != nil {
		t.Fatalf("newResetToken: %v", err)
	}
	if _, err := st.CreateInvite(context.Background(), store.Invite{
		Email:     "reader@example.com",
		Role:      "reader",
		TokenHash: hash,
		ExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
	}); err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	return token
}

// Форма приглашения не должна блокироваться нативной HTML5-валидацией:
// на мобильных браузерах она молча не отправляет форму и не показывает
// ошибку. Проверяем, что серверный рендер содержит novalidate и сохраняет
// поля/токен при ошибке ввода.
func TestInviteFormBypassesNativeValidation(t *testing.T) {
	srv, st := newTestServer(t)
	token := createTestInvite(t, st)
	w := do(t, srv, http.MethodGet, "/invite?token="+url.QueryEscape(token), nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /invite: %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "<form method=\"post\" action=\"/invite\" autocomplete=\"off\" novalidate data-password-match>") {
		t.Fatalf("в форме приглашения нет novalidate:\n%s", body)
	}
	if !strings.Contains(body, `name="token" value="`+token+`"`) {
		t.Fatal("в форме приглашения потерян токен")
	}
	if !strings.Contains(body, `data-password-match`) ||
		!strings.Contains(body, `/static/js/password-match.js?v=`) {
		t.Fatal("в форме приглашения не подключена подсветка несовпадения паролей")
	}
	script, err := staticFS.ReadFile("static/js/password-match.js")
	if err != nil {
		t.Fatalf("нет password-match.js: %v", err)
	}
	for _, want := range []string{"password-mismatch", "aria-invalid", "mismatchText", "is-error"} {
		if !strings.Contains(string(script), want) {
			t.Fatalf("password-match.js: нет %q", want)
		}
	}
}

// Короткий пароль должен доходить до сервера, показывать понятную ошибку
// и оставлять заполненную форму с токеном, а не исчезать в пустоту.
func TestInviteShortPasswordShowsErrorAndKeepsForm(t *testing.T) {
	srv, st := newTestServer(t)
	token := createTestInvite(t, st)
	pageURL := "/invite?token=" + url.QueryEscape(token)
	csrf := getCSRF(t, srv, pageURL, nil)

	form := url.Values{
		csrfFormField: {csrf},
		"token":       {token},
		"username":    {"newreader"},
		"password":    {"short"},
		"password2":   {"short"},
	}
	w := doWithCookies(t, srv, http.MethodPost, "/invite", form, nil, csrfCookieHTTP(csrf))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("POST /invite с коротким паролем: %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, want := range []string{
		`class="alert"`,
		`action="/invite"`,
		`name="token" value="` + token + `"`,
		`name="username" value="newreader"`,
		`name="password"`,
		`name="password2"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("после ошибки короткого пароля нет %q:\n%s", want, body)
		}
	}
	if _, err := st.GetUserByUsername(context.Background(), "newreader"); err == nil {
		t.Fatal("пользователь не должен создаваться при коротком пароле")
	}
}

// После исправления пароля по той же форме аккаунт создаётся.
func TestInviteValidRegistration(t *testing.T) {
	srv, st := newTestServer(t)
	token := createTestInvite(t, st)
	pageURL := "/invite?token=" + url.QueryEscape(token)
	csrf := getCSRF(t, srv, pageURL, nil)

	form := url.Values{
		csrfFormField: {csrf},
		"token":       {token},
		"username":    {"newreader"},
		"password":    {"password123"},
		"password2":   {"password123"},
	}
	w := doWithCookies(t, srv, http.MethodPost, "/invite", form, nil, csrfCookieHTTP(csrf))
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST /invite: %d: %s", w.Code, w.Body.String())
	}
	if loc := w.Header().Get("Location"); !strings.HasPrefix(loc, "/login?invited=1") {
		t.Fatalf("ожидался редирект на вход, получено %q", loc)
	}
	if _, err := st.GetUserByUsername(context.Background(), "newreader"); err != nil {
		t.Fatalf("пользователь не создан: %v", err)
	}
}
