package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/iAHTOH/eopds/internal/account/auth"
	"github.com/iAHTOH/eopds/internal/comms/emailcheck"
	"github.com/iAHTOH/eopds/internal/comms/mail"
	"github.com/iAHTOH/eopds/internal/store"
)

const inviteTTL = 7 * 24 * time.Hour

// Приглашения в библиотеку: отправление (из раздела «Пользователи») и
// регистрация по ссылке (/invite?token=...).
//
// Матрица: moderator может приглашать только читателей, admin — любую роль.
// Приглашение хранит только хеш токена (store.Invite).

func (s *Server) handleUserInvite(w http.ResponseWriter, r *http.Request) {
	actor := currentUser(r)
	if actor == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	_ = r.ParseForm()
	st := s.getStore()
	if st == nil {
		http.Error(w, "no store", http.StatusInternalServerError)
		return
	}

	email := strings.TrimSpace(r.PostFormValue("email"))
	role := r.PostFormValue("role")
	if role == "" {
		role = roleReader
	}
	if !emailcheck.ValidSyntax(email) {
		s.usersRedirect(w, r, "bad_email")
		return
	}
	if !assignableRole(actor, role) {
		s.usersRedirect(w, r, "forbidden")
		return
	}
	if !s.mailReady(r.Context()) {
		s.usersRedirect(w, r, "mail_off")
		return
	}
	// Адрес не должен быть уже закреплён за пользователем.
	if existing, err := st.GetUserByEmail(r.Context(), email); err == nil && existing != nil {
		s.usersRedirect(w, r, "email_exists")
		return
	}

	token, hash, err := newResetToken()
	if err != nil {
		s.log.Error("invite: token", "err", err)
		s.usersRedirect(w, r, "error")
		return
	}
	// Новое приглашение отменяет прежние для этого адреса.
	_ = st.DeleteInvitesByEmail(r.Context(), email)
	now := time.Now().UTC()
	if _, err := st.CreateInvite(r.Context(), store.Invite{
		Email:       email,
		Role:        role,
		TokenHash:   hash,
		ExpiresAt:   now.Add(inviteTTL).UnixMilli(),
		CreatedByID: actor.ID,
	}); err != nil {
		s.log.Error("invite: create", "err", err)
		s.usersRedirect(w, r, "error")
		return
	}

	link := s.requestBaseURL(r) + "/invite?token=" + url.QueryEscape(token)
	lang := mail.Lang(resolveLang(r))
	ttlText := "7 дней"
	if lang == "en" {
		ttlText = "7 days"
	}
	settings, err := st.GetMailSettings(r.Context())
	if err != nil || !settings.Enabled {
		s.usersRedirect(w, r, "mail_off")
		return
	}
	letter := mail.Invite(lang, "EOPDS", link, ttlText)
	s.mail.sendAsync(toMailSettings(settings), mail.Message{
		To:       email,
		Subject:  letter.Subject,
		Text:     letter.Text,
		HTML:     letter.HTML,
		Template: mail.TemplateInvite,
		Lang:     lang,
	})
	s.logEventUser(r.Context(), actor, store.EventInfo, "user.invite", map[string]string{
		"email": maskEmail(email), "role": role,
	})
	s.usersRedirect(w, r, "invite_ok")
}

func (s *Server) handleInvite(w http.ResponseWriter, r *http.Request) {
	if !s.isInstalled(r.Context()) {
		http.Redirect(w, r, "/install", http.StatusSeeOther)
		return
	}
	tr := s.translatorFor(r)
	token := r.URL.Query().Get("token")
	if token == "" && r.Method == http.MethodPost {
		_ = r.ParseForm()
		token = r.PostFormValue("token")
	}
	renderErr := func(msg string) {
		data := s.baseData(r)
		data["Title"] = "invite"
		data["Error"] = msg
		w.WriteHeader(http.StatusBadRequest)
		s.render(w, r, "invite", data)
	}
	renderForm := func(email, role, username string) {
		data := s.baseData(r)
		data["Title"] = "invite"
		data["Token"] = token
		data["Email"] = email
		data["Role"] = role
		data["Username"] = username
		s.render(w, r, "invite", data)
	}
	// Ошибка ввода на POST: оставляем форму и токен, чтобы пользователь мог
	// исправить логин/пароль без возврата по ссылке из письма.
	renderFormErr := func(msg, email, role, username string) {
		data := s.baseData(r)
		data["Title"] = "invite"
		data["Error"] = msg
		data["Token"] = token
		data["Email"] = email
		data["Role"] = role
		data["Username"] = username
		w.WriteHeader(http.StatusBadRequest)
		s.render(w, r, "invite", data)
	}

	st := s.getStore()
	if st == nil || token == "" {
		renderErr(tr("invite.bad_token"))
		return
	}
	inv, err := st.GetInviteByHash(r.Context(), hashToken(token))
	if err != nil {
		renderErr(tr("invite.bad_token"))
		return
	}

	if r.Method == http.MethodGet {
		renderForm(inv.Email, inv.Role, "")
		return
	}

	// POST: создаём пользователя по приглашению.
	_ = r.ParseForm()
	username := strings.TrimSpace(r.PostFormValue("username"))
	pw1 := r.PostFormValue("password")
	pw2 := r.PostFormValue("password2")
	if !usernameRe.MatchString(username) {
		renderFormErr(tr("invite.bad_username"), inv.Email, inv.Role, username)
		return
	}
	if len([]rune(pw1)) < resetMinPassword {
		renderFormErr(tr("reset.password_short"), inv.Email, inv.Role, username)
		return
	}
	if pw1 != pw2 {
		renderFormErr(tr("reset.password_mismatch"), inv.Email, inv.Role, username)
		return
	}
	hash, err := auth.HashPassword(pw1)
	if err != nil {
		s.log.Error("invite: hash", "err", err)
		renderFormErr(tr("login.err.internal"), inv.Email, inv.Role, username)
		return
	}
	// Регистрация по приглашению: пользователь сам задал пароль — must_change
	// не взводим. Роль — из приглашения (обычно reader).
	if _, err := st.CreateManagedUser(r.Context(), username, inv.Email, hash, inv.Role, false); err != nil {
		if errors.Is(err, store.ErrRootExists) {
			renderFormErr(tr("invite.username_taken"), inv.Email, inv.Role, username)
			return
		}
		s.log.Error("invite: create user", "err", err)
		renderFormErr(tr("login.err.internal"), inv.Email, inv.Role, username)
		return
	}
	_ = st.MarkInviteAccepted(r.Context(), inv.ID)
	// Адрес, на который пришло приглашение, считаем подтверждённым.
	if u, err := st.GetUserByUsername(r.Context(), username); err == nil && u != nil {
		confirmed, err := st.SetEmailVerified(r.Context(), u.ID, inv.Email, time.Now().UnixMilli())
		if err != nil {
			s.log.Warn("invite: verify address", "err", err)
		} else if confirmed {
			s.sendEmailConfirmed(st, r, u, inv.Email)
		}
	}
	s.log.Info("пользователь зарегистрирован по приглашению", "user", username)
	s.logEvent(r.Context(), store.EventInfo, "user.invite_accepted", map[string]string{
		"user": username, "email": maskEmail(inv.Email),
	})
	http.Redirect(w, r, "/login?invited=1&lang="+resolveLang(r), http.StatusSeeOther)
}
