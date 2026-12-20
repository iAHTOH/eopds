package web

import (
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/iAHTOH/eopds/internal/store"
)

// Для изменения привязки и токена бота CSRF проверяется и при HTTP Basic.
func (s *Server) requireChatAuth(next http.HandlerFunc) http.HandlerFunc {
	return s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		if hasBasicAuth(r) && !s.checkCSRF(r) {
			s.csrfFailed(w, r)
			return
		}
		next(w, r)
	})
}

func (s *Server) telegramProfileData(r *http.Request, u *store.User, data map[string]any) {
	if u.MustChangePassword {
		return
	}
	st := s.getStore()
	if st == nil {
		return
	}
	_, err := st.TelegramID(r.Context(), u.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.log.Warn("telegram: profile", "err", err)
		return
	}
	configured, name := s.telegramStatus()
	data["ShowTelegram"] = true
	data["TelegramConfigured"] = configured
	data["CanConfigureTelegram"] = rank(u.Role, u.IsRoot) >= 3
	data["TelegramLinked"] = err == nil
	data["TelegramUsername"] = name
}

func (s *Server) handleTelegramLink(w http.ResponseWriter, r *http.Request) {
	u, st := currentUser(r), s.getStore()
	_, name := s.telegramStatus()
	if u == nil || st == nil || name == "" {
		s.flash(w, r, "profile", "err", "telegram.unavailable")
		s.redirect(w, r, "/settings/profile#telegram")
		return
	}
	code, err := newSessionID()
	if err == nil {
		err = st.SaveTelegramLink(r.Context(), u.ID, hashToken(code), time.Now().Add(10*time.Minute))
	}
	if err != nil {
		message := "telegram.unavailable"
		if errors.Is(err, store.ErrTelegramLinked) {
			message = "telegram.already_linked"
		} else {
			s.log.Warn("telegram: create link", "err", err)
		}
		s.flash(w, r, "profile", "err", message)
		s.redirect(w, r, "/settings/profile#telegram")
		return
	}
	link := url.URL{Scheme: "https", Host: "t.me", Path: "/" + name, RawQuery: url.Values{"start": {code}}.Encode()}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, link.String(), http.StatusSeeOther)
}

func (s *Server) handleTelegramUnlink(w http.ResponseWriter, r *http.Request) {
	u, st := currentUser(r), s.getStore()
	if st == nil || u == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if err := st.UnlinkTelegram(r.Context(), u.ID); err != nil {
		s.log.Warn("telegram: unlink", "err", err)
		s.flash(w, r, "profile", "err", "telegram.unavailable")
	} else {
		s.flash(w, r, "profile", "ok", "telegram.unlinked")
	}
	s.redirect(w, r, "/settings/profile#telegram")
}

func (s *Server) handleTelegramNotifications(w http.ResponseWriter, r *http.Request) {
	u, st := currentUser(r), s.getStore()
	_, name := s.telegramStatus()
	msg, kind := "telegram.notify_saved", "ok"
	if u == nil || st == nil || name == "" {
		msg, kind = "telegram.unavailable", "err"
	} else if err := st.SetTelegramSubscriptions(r.Context(), u.ID,
		r.PostFormValue("direct_messages") == "1", r.PostFormValue("new_books") == "1"); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			msg, kind = "telegram.link_required", "err"
		} else {
			s.log.Warn("telegram: save notifications", "err", err)
			msg, kind = "telegram.notify_error", "err"
		}
	}
	s.flash(w, r, "profile", kind, msg)
	s.redirect(w, r, "/settings/profile#telegram")
}
