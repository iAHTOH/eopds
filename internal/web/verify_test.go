package web

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/account/auth"
	"github.com/iAHTOH/eopds/internal/comms/mail"
	"github.com/iAHTOH/eopds/internal/store"
)

// seedVerifyEnv готовит сервер к сценарию подтверждения адреса: пользователь
// с почтой, включённая почта, подменный отправитель и «пустой» резолвер.
func seedVerifyEnv(t *testing.T) (*Server, store.Store, int64) {
	t.Helper()
	srv, st := newTestServer(t)
	ctx := context.Background()
	srv.mail.setSender(newRecordingSender())
	srv.mailCheck = newStubChecker(t)
	hash, _ := auth.HashPassword("password")
	uid := createUserWithEmail(t, st, "reader", "reader@example.com", hash)
	if err := st.SaveMailSettings(ctx, store.MailSettings{
		Enabled: true, Host: "smtp.example.com", Port: 587, Security: "starttls",
		FromAddr: "lib@example.com",
	}, 0); err != nil {
		t.Fatalf("mail settings: %v", err)
	}
	return srv, st, uid
}

// hasFlash проверяет, что в ответе-редиректе выставлен flash-cookie
// flash_<page>_<kind> со значением key.
func hasFlash(w *http.Response, page, kind, key string) bool {
	name := "flash_" + page + "_" + kind
	for _, c := range w.Cookies() {
		if c.Name == name && c.Value == key {
			return true
		}
	}
	return false
}

// tokenFromLetter вытаскивает token из ссылки /verify?token= в письме.
func tokenFromLetter(t *testing.T, msg mail.Message) string {
	t.Helper()
	const marker = "/verify?token="
	idx := strings.Index(msg.Text, marker)
	if idx < 0 {
		t.Fatalf("в письме нет ссылки подтверждения: %s", msg.Text)
	}
	token := msg.Text[idx+len(marker):]
	if i := strings.IndexAny(token, "\r\n <"); i >= 0 {
		token = token[:i]
	}
	return token
}

// codeFromLetter вытаскивает 6-значный код подтверждения из письма.
// В письме код выводится как «123 456»; в тексте ищем 6 цифр через пробел.
func codeFromLetter(t *testing.T, msg mail.Message) string {
	t.Helper()
	re := regexp.MustCompile(`\b(\d{3}) (\d{3})\b`)
	m := re.FindStringSubmatch(msg.Text)
	if m == nil {
		t.Fatalf("в письме нет 6-значного кода: %s", msg.Text)
	}
	return m[1] + m[2]
}

// В одном письме приходят и ссылка, и 6-значный код. Ввод кода в профиле
// подтверждает адрес; код не «сжигает» ссылку (мы гасим кодовый токен, а не
// ссылочный), поэтому после подтверждения попытка по ссылке даёт «уже».
func TestEmailVerificationByCode(t *testing.T) {
	srv, st, uid := seedVerifyEnv(t)
	rec := srv.mail.sender().(*recordingSender)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("reader", "password")}

	// Сохранение профиля с новым адресом → письмо со ссылкой и кодом.
	w := do(t, srv, http.MethodPost, "/settings/profile", url.Values{
		"email": {"code@example.com"},
	}, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("save profile: %d", w.Code)
	}
	waitFor(t, 2*time.Second, func() bool { _, ok := rec.last(); return ok })
	msg, _ := rec.last()
	if !strings.Contains(msg.Text, "/verify?token=") {
		t.Fatal("в письме нет ссылки")
	}
	code := codeFromLetter(t, msg)

	// В профиле видна форма ввода кода.
	w = do(t, srv, http.MethodGet, "/settings/profile", nil, hdr)
	if !strings.Contains(w.Body.String(), `action="/settings/profile/verify/code"`) {
		t.Fatal("в профиле нет формы ввода кода")
	}

	// Неверный код — ошибка, адрес не подтверждён.
	w = do(t, srv, http.MethodPost, "/settings/profile/verify/code",
		url.Values{"code": {"000000"}}, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("код: ожидался редирект, получен %d", w.Code)
	}
	if !hasFlash(w.Result(), "profile", "err", "verify.err.bad_code") {
		t.Fatal("ожидалась ошибка verify.err.bad_code на неверный код")
	}
	if u, _ := st.GetUserByID(context.Background(), uid); u.EmailVerifiedAt != 0 {
		t.Fatal("адрес не должен подтверждаться неверным кодом")
	}

	// Верный код (с пробелом, как в письме) — подтверждение.
	spaced := code[:3] + " " + code[3:]
	w = do(t, srv, http.MethodPost, "/settings/profile/verify/code",
		url.Values{"code": {spaced}}, hdr)
	if !hasFlash(w.Result(), "profile", "ok", "verify.ok_code") {
		t.Fatal("ожидалось сообщение verify.ok_code")
	}
	waitFor(t, 2*time.Second, func() bool {
		letter, _ := rec.last()
		return letter.Template == mail.TemplateEmailConfirmed && letter.To == "code@example.com"
	})

	u, _ := st.GetUserByID(context.Background(), uid)
	if u.EmailVerifiedAt == 0 {
		t.Fatal("адрес не подтверждён по коду")
	}

	// После подтверждения оба токена (ссылка и код) погашены: переход по
	// ссылке из того же письма уже не подтверждает ничего — токен удалён.
	if _, err := st.ActiveEmailToken(context.Background(), uid, store.TokenVerifyEmail); err == nil {
		t.Fatal("ссылочный токен должен быть удалён после подтверждения кодом")
	}
	if _, err := st.ActiveEmailToken(context.Background(), uid, kindCodeVerify); err == nil {
		t.Fatal("кодовый токен должен быть удалён после подтверждения")
	}
	w = do(t, srv, http.MethodGet, "/verify?token="+url.QueryEscape(tokenFromLetter(t, msg)), nil, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("ссылка после подтверждения кодом должна отклоняться: %d", w.Code)
	}

	// Поле ввода кода больше не показывается — адрес подтверждён.
	w = do(t, srv, http.MethodGet, "/settings/profile", nil, hdr)
	if strings.Contains(w.Body.String(), `action="/settings/profile/verify/code"`) {
		t.Fatal("после подтверждения форма ввода кода не должна показываться")
	}
}

// Подтверждение по ссылке и по коду в одном сценарии: код не требуется.
func TestEmailVerificationLinkStillWorks(t *testing.T) {
	srv, st, uid := seedVerifyEnv(t)
	rec := srv.mail.sender().(*recordingSender)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("reader", "password")}

	do(t, srv, http.MethodPost, "/settings/profile", url.Values{"email": {"l@example.com"}}, hdr)
	waitFor(t, 2*time.Second, func() bool { _, ok := rec.last(); return ok })
	msg, _ := rec.last()

	w := do(t, srv, http.MethodGet, "/verify?token="+url.QueryEscape(tokenFromLetter(t, msg)), nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("verify: %d", w.Code)
	}
	if u, _ := st.GetUserByID(context.Background(), uid); u.EmailVerifiedAt == 0 {
		t.Fatal("адрес не подтверждён по ссылке")
	}
}

// Смена адреса в профиле отправляет письмо подтверждения, а переход по
// ссылке помечает адрес подтверждённым.
func TestEmailVerificationFlow(t *testing.T) {
	srv, st, uid := seedVerifyEnv(t)
	rec := srv.mail.sender().(*recordingSender)
	if err := st.SetSetting(context.Background(), settingBaseURL, "https://library.example.com", 0); err != nil {
		t.Fatal(err)
	}
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("reader", "password")}

	// 1. Сохранение профиля с новым адресом.
	w := do(t, srv, http.MethodPost, "/settings/profile", url.Values{
		"display_name": {"Читатель"}, "email": {"new@example.com"},
	}, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("save profile: %d: %s", w.Code, w.Body.String())
	}
	waitFor(t, 2*time.Second, func() bool { _, ok := rec.last(); return ok })
	msg, _ := rec.last()
	if msg.Template != mail.TemplateVerifyEmail || msg.To != "new@example.com" || msg.UserID != uid {
		t.Fatalf("неожиданное письмо: %+v", msg)
	}

	u, err := st.GetUserByID(context.Background(), uid)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if u.Email == nil || *u.Email != "new@example.com" || u.EmailVerifiedAt != 0 {
		t.Fatalf("адрес должен быть неподтверждённым: %+v", u)
	}

	// 2. Страница профиля показывает «не подтверждён» и кнопку отправки.
	w = do(t, srv, http.MethodGet, "/settings/profile", nil, hdr)
	body := w.Body.String()
	tr := srv.i18n.Translator("en")
	if !strings.Contains(body, `<span class="badge badge-admin">`+tr("profile.email_unverified")+`</span>`) {
		t.Error("в профиле нет оранжевого статуса неподтверждённой почты")
	}
	if !strings.Contains(body, `action="/settings/profile/verify"`) {
		t.Error("в профиле нет кнопки повторной отправки письма")
	}

	// 3. Переход по ссылке (без входа — другой клиент).
	token := tokenFromLetter(t, msg)
	w = do(t, srv, http.MethodGet, "/verify?token="+url.QueryEscape(token), nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("verify: %d: %s", w.Code, w.Body.String())
	}
	u, _ = st.GetUserByID(context.Background(), uid)
	if u.EmailVerifiedAt == 0 {
		t.Fatal("адрес не подтверждён после перехода по ссылке")
	}
	w = do(t, srv, http.MethodGet, "/settings/profile", nil, hdr)
	if !strings.Contains(w.Body.String(), `<span class="badge badge-reader">`+tr("profile.email_verified")+`</span>`) {
		t.Error("в профиле нет зелёного статуса подтверждённой почты")
	}

	// 4. Повторный переход по той же ссылке — идемпотентно, «уже подтверждён».
	w = do(t, srv, http.MethodGet, "/verify?token="+url.QueryEscape(token), nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("повторный переход: %d", w.Code)
	}

	waitFor(t, 2*time.Second, func() bool {
		letter, _ := rec.last()
		return letter.Template == mail.TemplateEmailConfirmed
	})
	welcome, _ := rec.last()
	if welcome.To != "new@example.com" || !strings.Contains(welcome.HTML, "https://library.example.com/opds") || !strings.Contains(welcome.Text, "https://library.example.com/settings/profile#opds") {
		t.Fatalf("welcome letter does not contain the OPDS setup: %+v", welcome)
	}
	sent, err := st.ListMailSent(context.Background(), 10)
	if err != nil || len(sent) != 2 {
		t.Fatalf("one verification and one welcome letter expected: %d, %v", len(sent), err)
	}

	// 5. В журнале есть событие подтверждения.
	evts, _ := st.SystemEvents(context.Background(), 50)
	found := false
	for _, e := range evts {
		if e.Category == "mail.email_verified" {
			found = true
		}
	}
	if !found {
		t.Fatal("нет события mail.email_verified")
	}
}

// Переход по устаревшей ссылке после смены адреса не подтверждает новый адрес.
func TestEmailVerificationStaleLink(t *testing.T) {
	srv, st, uid := seedVerifyEnv(t)
	rec := srv.mail.sender().(*recordingSender)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("reader", "password")}

	do(t, srv, http.MethodPost, "/settings/profile", url.Values{"email": {"first@example.com"}}, hdr)
	waitFor(t, 2*time.Second, func() bool { _, ok := rec.last(); return ok })
	first, _ := rec.last()
	token := tokenFromLetter(t, first)

	// Адрес сменился до перехода по ссылке.
	do(t, srv, http.MethodPost, "/settings/profile", url.Values{"email": {"second@example.com"}}, hdr)

	w := do(t, srv, http.MethodGet, "/verify?token="+url.QueryEscape(token), nil, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("устаревшая ссылка должна отклоняться: %d", w.Code)
	}
	u, _ := st.GetUserByID(context.Background(), uid)
	if u.EmailVerifiedAt != 0 {
		t.Fatal("адрес не должен подтверждаться устаревшей ссылкой")
	}
}

// Повторная отправка письма соблюдает лимит на аккаунт.
func TestResendVerificationRateLimited(t *testing.T) {
	srv, _, _ := seedVerifyEnv(t)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("reader", "password")}
	lim := srv.mail.limiterFor("verify.user", verifyResendLimit, verifyResendWindow)
	lim.Reset()
	srv.mail.limiterFor("verify.ip", verifyIPLimit, verifyIPWindow).Reset()

	send := func() string {
		w := do(t, srv, http.MethodPost, "/settings/profile/verify", url.Values{}, hdr)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("resend: %d", w.Code)
		}
		return w.Header().Get("Location")
	}
	// Первые запросы проходят, письмо ставится в отправку.
	for i := 0; i < verifyResendLimit; i++ {
		send()
	}
	// Лимит исчерпан: ошибка в flash-сообщении.
	// (flash хранится в cookie ответа редиректа)
	w := do(t, srv, http.MethodPost, "/settings/profile/verify", url.Values{}, hdr)
	found := false
	for _, c := range w.Result().Cookies() {
		if c.Name == "flash_profile_err" && c.Value == "verify.err.rate_limited" {
			found = true
		}
	}
	if !found {
		t.Fatal("ожидалось сообщение verify.err.rate_limited")
	}
}

// Без включённой почты письмо не отправляется и переотправка недоступна.
func TestVerificationNeedsMail(t *testing.T) {
	srv, st := newTestServer(t)
	hash, _ := auth.HashPassword("password")
	uid, err := st.(*store.DBStore).CreateUser(context.Background(), "reader", "", hash, "reader")
	if err != nil {
		t.Fatalf("user: %v", err)
	}
	// Адрес задан, но почта не настроена: сохранение не отправляет письмо.
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("reader", "password")}
	rec := newRecordingSender()
	srv.mail.setSender(rec)
	w := do(t, srv, http.MethodPost, "/settings/profile", url.Values{"email": {"r@example.com"}}, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("save: %d", w.Code)
	}
	time.Sleep(50 * time.Millisecond)
	if _, ok := rec.last(); ok {
		t.Fatal("без настроенной почты письмо отправляться не должно")
	}
	u, _ := st.GetUserByID(context.Background(), uid)
	if u.Email == nil || *u.Email != "r@example.com" {
		t.Fatal("адрес должен сохраниться без подтверждения")
	}
}
