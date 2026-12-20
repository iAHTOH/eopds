package web

import (
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/iAHTOH/eopds/internal/store"
)

// Привязка даёт доступ к аккаунту вне сайта, поэтому токен формы нужен
// даже при HTTP Basic. Обычные настройки профиля используют requireAuth.
func (s *Server) requireTelegramProfile(next http.HandlerFunc) http.HandlerFunc {
	return s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		if hasBasicAuth(r) && !s.checkCSRF(r) {
			s.csrfFailed(w, r)
			return
		}
		next(w, r)
	})
}

func (s *Server) telegramProfileData(r *http.Request, u *store.User, data map[string]any) {
	if s.telegram == nil || u.MustChangePassword {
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
	data["TelegramEnabled"] = true
	data["TelegramLinked"] = err == nil
	data["TelegramUsername"] = s.botUsername()
}

func (s *Server) handleTelegramLink(w http.ResponseWriter, r *http.Request) {
	u, st := currentUser(r), s.getStore()
	name := s.botUsername()
	if u == nil || st == nil || s.telegram == nil || name == "" {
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
