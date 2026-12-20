package web

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/iAHTOH/eopds/internal/comms/emailcheck"
	"github.com/iAHTOH/eopds/internal/comms/mail"
	"github.com/iAHTOH/eopds/internal/store"
)

// Подтверждение адреса электронной почты.
//
// Сценарий:
//  1. Пользователь сохраняет профиль с новым адресом (или админ меняет адрес
//     в настройках пользователей) → адрес считается неподтверждённым
//     (store.UpdateProfile сбрасывает email_verified_at при смене адреса).
//  2. На новый адрес уходит ОДНО письмо с двумя способами подтверждения:
//     ссылка /verify?token=... и 6-значный код для ввода в профиле. Оба — на
//     разные токены (store.TokenVerifyEmail и kindCodeVerify), в БД только
//     SHA-256, срок жизни verifyTTL.
//  3. Переход по ссылке (GET /verify) ИЛИ ввод кода (POST
//     /settings/profile/verify/code) помечает адрес подтверждённым
//     (store.SetEmailVerified привязывает отметку к адресу — если он успел
//     смениться, отметка не ставится). После подтверждения оба токена гасятся,
//     оставшаяся ссылка из письма уже не действует.
//
// Переотправка — кнопка в профиле: не чаще verifyResendLimit запросов в
// verifyResendWindow на аккаунт и не чаще verifyIPLimit на IP (защита от
// использования портала как «генератора писем»).
//
// Подтверждение не блокирует вход и не влияет на права: это признак
// «адрес проверен» для будущих уведомлений (этап 6 дорожной карты).

const (
	// verifyTTL — срок жизни ссылки подтверждения (щедрый: письмо может
	// попасть в спам и быть прочитано позже).
	verifyTTL = 72 * time.Hour
	// Лимиты переотправки письма подтверждения.
	verifyResendLimit  = 3
	verifyResendWindow = time.Hour
	verifyIPLimit      = 10
	verifyIPWindow     = time.Hour
)

// verifyTokenTTLText — срок жизни ссылки для текста письма.
func verifyTokenTTLText(lang string) string {
	if lang == "en" {
		return "72 hours"
	}
	return "72 часа"
}

// startEmailVerification создаёт токен и ставит письмо подтверждения.
// При повторной отправке прежние ссылки подтверждения отменяются.
// Возвращает id токена (0 — не удалось создать).
func (s *Server) startEmailVerification(r *http.Request, u *store.User, email string) int64 {
	st := s.getStore()
	if st == nil || u == nil {
		return 0
	}
	email = strings.TrimSpace(email)
	if email == "" {
		return 0
	}
	ctx := context.WithoutCancel(r.Context())
	settings, err := st.GetMailSettings(ctx)
	if err != nil || !settings.Enabled {
		return 0
	}
	token, hash, err := newResetToken()
	if err != nil {
		s.log.Error("подтверждение адреса: токен", "err", err)
		return 0
	}
	// Новый запрос отменяет предыдущие ссылки подтверждения.
	_ = st.DeleteEmailTokens(ctx, u.ID, store.TokenVerifyEmail)
	now := time.Now().UTC()
	id, err := st.CreateEmailToken(ctx, store.EmailToken{
		UserID:    u.ID,
		Email:     email,
		Kind:      store.TokenVerifyEmail,
		TokenHash: hash,
		TS:        now.UnixMilli(),
		ExpiresAt: now.Add(verifyTTL).UnixMilli(),
	})
	if err != nil {
		s.log.Error("подтверждение адреса: сохранение токена", "err", err)
		return 0
	}

	link := s.requestBaseURL(r) + "/verify?token=" + url.QueryEscape(token)
	// Язык письма — по языку интерфейса пользователя (см. langForMail).
	lang := langForMail(r, u)
	// Одно письмо содержит и ссылку, и 6-значный код. Код — отдельный токен
	// того же вида verify_email (хранится только SHA-256), чтобы ввод кода
	// не сжигал ссылку и наоборот.
	code := newVerifyCode()
	codeID, cerr := st.CreateEmailToken(ctx, store.EmailToken{
		UserID:    u.ID,
		Email:     email,
		Kind:      kindCodeVerify,
		TokenHash: hashToken(code.Normalized()),
		TS:        now.UnixMilli(),
		ExpiresAt: now.Add(verifyTTL).UnixMilli(),
	})
	if cerr != nil {
		// Письмо с одной ссылкой лучше, чем вообще без письма.
		s.log.Warn("подтверждение адреса: код не сохранён", "err", cerr)
		code = verifyCode{}
	} else {
		_ = codeID
	}
	letter := mail.VerifyEmail(lang, "EOPDS", u.Username, link, verifyTokenTTLText(lang), code.Display())
	s.mail.sendAsync(toMailSettings(settings), mail.Message{
		To:       email,
		ToName:   u.Username,
		Subject:  letter.Subject,
		Text:     letter.Text,
		HTML:     letter.HTML,
		Template: mail.TemplateVerifyEmail,
		Lang:     lang,
		UserID:   u.ID,
	})
	s.logEvent(ctx, store.EventInfo, "mail.verify_email_sent", map[string]string{
		"email": maskEmail(email),
	})
	return id
}

// shouldSendVerification решает, нужно ли отправлять письмо подтверждения
// после сохранения профиля: адрес задан, изменился и почта настроена.
func (s *Server) shouldSendVerification(r *http.Request, newEmail, oldEmail string) bool {
	newEmail = strings.TrimSpace(newEmail)
	if newEmail == "" || strings.EqualFold(newEmail, strings.TrimSpace(oldEmail)) {
		return false
	}
	if !emailcheck.ValidSyntax(newEmail) {
		return false
	}
	return s.mailReady(r.Context())
}

// handleVerifyConfirm обрабатывает переход по ссылке письма (GET /verify).
//
// Доступен без входа: ссылка может быть открыта на другом устройстве.
// Результат показывается страницей verify.html (успех / ошибка) — без
// автоматического редиректа, чтобы пользователь увидел состояние адреса.
//
// Коды ответа: 200 — адрес подтверждён (в том числе повторно, если отметка
// уже стояла), 400 — ссылка недействительна/устарела или адрес в профиле
// успел смениться.
func (s *Server) handleVerifyConfirm(w http.ResponseWriter, r *http.Request) {
	if !s.isInstalled(r.Context()) {
		http.Redirect(w, r, "/install", http.StatusSeeOther)
		return
	}
	tr := s.translatorFor(r)
	// render показывает результат; msg — ключ i18n.
	render := func(ok bool, msg string) {
		data := s.baseData(r)
		data["Title"] = "verify"
		data["Verified"] = ok
		data["Message"] = tr(msg)
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
		}
		s.render(w, r, "verify", data)
	}

	st := s.getStore()
	token := r.URL.Query().Get("token")
	if st == nil || token == "" {
		render(false, "verify.bad_token")
		return
	}
	hash := hashToken(token)

	// Действующий токен. Если его нет — возможно, ссылку открыли повторно
	// (токен уже использован). Тогда ищем среди использованных: переход по
	// такой ссылке на уже подтверждённый адрес — не ошибка (антивирусный
	// сканер почты, повторное открытие письма), показываем «уже подтверждён».
	used := false
	tok, err := st.GetEmailToken(r.Context(), hash, store.TokenVerifyEmail)
	if err != nil {
		t, uerr := st.UsedEmailToken(r.Context(), hash, store.TokenVerifyEmail)
		if uerr != nil {
			render(false, "verify.bad_token")
			return
		}
		tok, used = t, true
	}

	u, err := st.GetUserByID(r.Context(), tok.UserID)
	if err != nil || u == nil || !u.IsActive {
		render(false, "verify.bad_token")
		return
	}

	// Адрес в профиле мог смениться после отправки письма: подтверждать
	// устаревший адрес нельзя.
	currentEmail := ""
	if u.Email != nil {
		currentEmail = strings.TrimSpace(*u.Email)
	}
	if !strings.EqualFold(currentEmail, strings.TrimSpace(tok.Email)) {
		if !used {
			_ = st.UseEmailToken(r.Context(), tok.ID)
		}
		render(false, "verify.email_changed")
		return
	}
	if u.EmailVerifiedAt > 0 {
		render(true, "verify.already")
		return
	}
	if used {
		// Ссылка уже использована, а отметки нет — состояние разошлось.
		render(false, "verify.bad_token")
		return
	}

	now := time.Now().UTC().UnixMilli()
	confirmed, err := st.SetEmailVerified(r.Context(), u.ID, tok.Email, now)
	if err != nil {
		s.log.Error("подтверждение адреса: сохранение", "err", err)
		render(false, "verify.bad_token")
		return
	}
	if !confirmed {
		fresh, err := st.GetUserByID(r.Context(), u.ID)
		if err == nil && fresh.IsActive && fresh.EmailVerifiedAt > 0 && fresh.Email != nil && strings.EqualFold(*fresh.Email, tok.Email) {
			render(true, "verify.already")
		} else {
			render(false, "verify.email_changed")
		}
		return
	}
	_ = st.UseEmailToken(r.Context(), tok.ID)
	// Адрес подтверждён — оба способа из письма больше не нужны: гасим и
	// ссылочный токен (текущий), и все оставшиеся кодовые токены.
	_ = st.DeleteEmailTokens(r.Context(), u.ID, kindCodeVerify)

	s.log.Info("адрес подтверждён", "user", u.Username)
	s.logEventUser(r.Context(), u, store.EventInfo, "mail.email_verified", map[string]string{
		"email": maskEmail(tok.Email),
	})
	s.sendEmailConfirmed(st, r, u, tok.Email)
	render(true, "verify.done")
}

// sendEmailConfirmed welcomes a reader after the verification update succeeds.
func (s *Server) sendEmailConfirmed(st store.Store, r *http.Request, u *store.User, email string) {
	raw, err := st.GetMailSettings(r.Context())
	if err != nil || !raw.Enabled {
		return
	}
	settings := toMailSettings(raw)
	if !settings.Configured() {
		return
	}
	lang := langForMail(r, u)
	base := s.requestBaseURL(r)
	letter := mail.EmailConfirmed(lang, u.NameForGreeting(), u.Username, base+"/opds", base+"/settings/profile#opds")
	s.mail.sendAsync(settings, mail.Message{
		To: email, ToName: u.NameForGreeting(), Subject: letter.Subject, Text: letter.Text, HTML: letter.HTML,
		Template: mail.TemplateEmailConfirmed, Lang: lang, UserID: u.ID,
	})
}

// verifyCode — шестизначный код подтверждения адреса из письма.
//
// Код — альтернатива переходу по ссылке: его вводят в профиле, когда письмо
// открыто на другом устройстве. Код и ссылка живут в одном письме, но это
// ДВА РАЗНЫХ токена: пока адрес не подтверждён, работают оба; после
// подтверждения (любым способом) оба гасятся.
//
// Хранение — те же email_tokens: token_hash = SHA-256(кода). Срок жизни
// совпадает со ссылкой (verifyTTL). Защита от перебора — лимит попыток
// на токен (verifyCodeAttempts) и на IP (verifyIPLimit).
type verifyCode struct {
	digits string // «123456» — то, что уходит в письмо и вводится пользователем
}

// Normalized — код без пробелов/разделителей (та форма, в которой он хешируется).
func (c verifyCode) Normalized() string { return c.digits }

// Display — код для письма с пробелом-разделителем: «123 456».
func (c verifyCode) Display() string {
	if len(c.digits) != 6 {
		return ""
	}
	return c.digits[:3] + " " + c.digits[3:]
}

// newVerifyCode генерирует криптостойкий 6-значный код (ведущие нули
// допустимы, 000000..999999 — равномерно через модуль).
func newVerifyCode() verifyCode {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// Совсем неожиданно (источник энтропии недоступен) — не выдаём код.
		return verifyCode{}
	}
	n := binary.BigEndian.Uint64(b[:]) % 1000000
	return verifyCode{digits: fmt.Sprintf("%06d", n)}
}

// normalizeCodeInput приводит введённый код к виду цифр: убирает пробелы,
// дефисы и прочие разделители («123 456», «123-456» → «123456»).
func normalizeCodeInput(s string) string {
	var sb strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

// Приём кода в профиле: сколько неверных попыток допускается на один токен,
// прежде чем он будет аннулирован (защита от подбора 6 цифр).
const verifyCodeAttempts = 5

// kindCodeVerify — вид токена для 6-значного кода. Отдельный от
// store.TokenVerifyEmail (ссылка), чтобы код и ссылка из одного письма
// удалялись/гасились независимо и не «сжигали» друг друга.
const kindCodeVerify = "verify_email_code"

// handleVerifyCode принимает 6-значный код из письма (POST
// /settings/profile/verify/code) и помечает адрес подтверждённым. Требует
// входа. Коды ошибок — flash-параметры на /settings/profile. Есть только у
// пользователя, который видит форму в профиле.
//
// Результаты (в flash, err|ok):
//   - verify.err.no_code — код не указан;
//   - verify.err.bad_code — код неверный/просрочен (или попыток слишком много);
//   - verify.err.rate_limited — превышен лимит по IP;
//   - verify.err.already — адрес уже подтверждён;
//   - verify.err.email_changed — адрес в профиле сменился;
//   - verify.ok_code — адрес подтверждён кодом (и при успехе, и при повторе).
func (s *Server) handleVerifyCode(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	st := s.getStore()
	if u == nil || st == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	back := "/settings/profile"
	fail := func(key string) {
		s.flash(w, r, "profile", "err", key)
		s.redirect(w, r, back)
	}

	// Лимит по IP: один IP не может перебирать коды чужих аккаунтов.
	byIP := s.mail.limiterFor("verify.code.ip", verifyIPLimit, verifyIPWindow)
	if okIP, wait := byIP.Allow(clientIP(r)); !okIP {
		s.log.Warn("подтверждение адреса кодом: превышен лимит по IP")
		s.logEvent(r.Context(), store.EventWarn, "mail.verify_code_rate_limited", map[string]string{
			"by_ip":       "1",
			"retry_after": retryAfterHeader(wait),
		})
		fail("verify.err.rate_limited")
		return
	}

	code := normalizeCodeInput(r.FormValue("code"))
	if len(code) != 6 {
		fail("verify.err.no_code")
		return
	}

	fresh, err := st.GetUserByID(r.Context(), u.ID)
	if err != nil || fresh == nil {
		fail("verify.err.bad_code")
		return
	}
	if fresh.EmailVerifiedAt > 0 {
		fail("verify.err.already")
		return
	}

	hash := hashToken(code)
	tok, err := st.GetEmailToken(r.Context(), hash, kindCodeVerify)
	if err != nil {
		// Не действующий: либо код устарел/просрочен, либо это код-«ссылочный»
		// токен (у него другой формат) — в обоих случаях код неверный.
		// Действующему токену того же пользователя засчитываем неудачную
		// попытку: после verifyCodeAttempts промахов он аннулируется.
		s.bumpCodeAttempts(r, fresh.ID)
		fail("verify.err.bad_code")
		return
	}

	// Код должен принадлежать текущему пользователю и адресу из профиля.
	currentEmail := ""
	if fresh.Email != nil {
		currentEmail = strings.TrimSpace(*fresh.Email)
	}
	if tok.UserID != fresh.ID {
		s.bumpCodeAttempts(r, fresh.ID)
		fail("verify.err.bad_code")
		return
	}
	if !strings.EqualFold(currentEmail, strings.TrimSpace(tok.Email)) {
		_ = st.UseEmailToken(r.Context(), tok.ID)
		fail("verify.err.email_changed")
		return
	}

	now := time.Now().UTC().UnixMilli()
	confirmed, err := st.SetEmailVerified(r.Context(), fresh.ID, tok.Email, now)
	if err != nil {
		s.log.Error("подтверждение адреса кодом: сохранение", "err", err)
		fail("verify.err.bad_code")
		return
	}
	if !confirmed {
		fail("verify.err.bad_code")
		return
	}
	_ = st.UseEmailToken(r.Context(), tok.ID)
	// Адрес подтверждён — оба способа из письма больше не нужны. Гасим все
	// токены подтверждения: и ссылочные (verify_email, включая ту, что в
	// этом же письме), и кодовые (verify_email_code).
	_ = st.DeleteEmailTokens(r.Context(), fresh.ID, store.TokenVerifyEmail)
	_ = st.DeleteEmailTokens(r.Context(), fresh.ID, kindCodeVerify)

	s.log.Info("адрес подтверждён кодом", "user", fresh.Username)
	s.logEventUser(r.Context(), fresh, store.EventInfo, "mail.email_verified", map[string]string{
		"email":  maskEmail(tok.Email),
		"method": "code",
	})
	s.sendEmailConfirmed(st, r, fresh, tok.Email)
	s.flash(w, r, "profile", "ok", "verify.ok_code")
	s.redirect(w, r, back)
}

// codeAttemptsKey — имя лимитера для учёта неудачных попыток по токену/адресу.
const codeAttemptsKey = "verify.code.attempts"

// bumpCodeAttempts увеличивает счётчик неудачных попыток ввода кода для
// пользователя и, при превышении verifyCodeAttempts, аннулирует его кодовые
// токены (защита от перебора). Счётчик — в памяти процесса (как прочие
// лимиты почты), с большим окном, достаточным для смысла срока код-токена.
func (s *Server) bumpCodeAttempts(r *http.Request, userID int64) {
	// Окно «без сброса»: накопитель живёт не дольше срока самого кода.
	lim := s.mail.limiterFor(codeAttemptsKey, verifyCodeAttempts, verifyTTL)
	ok, _ := lim.Allow("u" + itoa64(userID))
	if ok {
		return // попытка засчитана, лимит ещё не достигнут
	}
	// Лимит исчерпан: все кодовые токены пользователя гасим.
	if st := s.getStore(); st != nil {
		_ = st.DeleteEmailTokens(context.WithoutCancel(r.Context()), userID, kindCodeVerify)
	}
	s.log.Warn("подтверждение адреса кодом: превышено число попыток", "user_id", userID)
	s.logEvent(context.WithoutCancel(r.Context()), store.EventWarn, "mail.verify_code_attempts", map[string]string{
		"attempts": itoa64(verifyCodeAttempts),
	})
}

// handleResendVerification повторно отправляет письмо подтверждения
// (POST /settings/profile/verify). Требует входа.
func (s *Server) handleResendVerification(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	st := s.getStore()
	if u == nil || st == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	back := "/settings/profile"
	fail := func(key string) {
		s.flash(w, r, "profile", "err", key)
		s.redirect(w, r, back)
	}

	// Перечитываем пользователя: адрес мог измениться в другой вкладке.
	fresh, err := st.GetUserByID(r.Context(), u.ID)
	if err != nil {
		fail("profile.err_save")
		return
	}
	email := ""
	if fresh.Email != nil {
		email = strings.TrimSpace(*fresh.Email)
	}
	if email == "" {
		fail("verify.err.no_email")
		return
	}
	if fresh.EmailVerifiedAt > 0 {
		fail("verify.err.already")
		return
	}
	if !s.mailReady(r.Context()) {
		fail("verify.err.mail_off")
		return
	}
	if !emailcheck.ValidSyntax(email) {
		fail("verify.err.bad_email")
		return
	}

	// Лимиты: на аккаунт и на IP — чтобы письма не превратились в спам.
	byUser := s.mail.limiterFor("verify.user", verifyResendLimit, verifyResendWindow)
	byIP := s.mail.limiterFor("verify.ip", verifyIPLimit, verifyIPWindow)
	okUser, waitUser := byUser.Allow(itoa64(fresh.ID))
	okIP, waitIP := byIP.Allow(clientIP(r))
	if !okUser || !okIP {
		wait := waitUser
		if waitIP > wait {
			wait = waitIP
		}
		s.log.Warn("подтверждение адреса: превышен лимит запросов",
			"by_user", !okUser, "by_ip", !okIP)
		s.logEvent(r.Context(), store.EventWarn, "mail.verify_rate_limited", map[string]string{
			"email":       maskEmail(email),
			"by_account":  onOff(!okUser),
			"by_ip":       onOff(!okIP),
			"retry_after": retryAfterHeader(wait),
		})
		fail("verify.err.rate_limited")
		return
	}

	if s.startEmailVerification(r, fresh, email) == 0 {
		fail("verify.err.send")
		return
	}
	s.logEventUser(r.Context(), fresh, store.EventInfo, "profile.verify_request", nil)
	s.flash(w, r, "profile", "ok", "verify.ok_sent")
	s.redirect(w, r, back)
}
