package web

import (
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/iAHTOH/eopds/internal/store"
)

const whatsappProfile = "/settings/profile#whatsapp"

func (s *Server) whatsappProfileData(r *http.Request, u *store.User, data map[string]any) {
	if u.MustChangePassword {
		return
	}
	st := s.getStore()
	if st == nil {
		return
	}
	linkedBot, err := st.WhatsAppLink(r.Context(), u.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.log.Warn("whatsapp: could not read profile link")
		return
	}
	status := s.whatsapp.Status()
	data["ShowWhatsApp"] = true
	data["WhatsAppReady"] = status.State == "connected" && status.Number != ""
	data["WhatsAppNumber"] = status.Number
	data["WhatsAppState"] = status.State
	data["WhatsAppLinked"] = err == nil && (status.Number == "" || linkedBot == status.Number)
	data["CanConfigureWhatsApp"] = rank(u.Role, u.IsRoot) >= 3
}

func (s *Server) handleWhatsAppLink(w http.ResponseWriter, r *http.Request) {
	u, st, status := currentUser(r), s.getStore(), s.whatsapp.Status()
	if u == nil || st == nil || status.State != "connected" || status.Number == "" {
		s.flash(w, r, "profile", "err", "whatsapp.unavailable")
		s.redirect(w, r, whatsappProfile)
		return
	}
	code, err := newSessionID()
	if err == nil {
		err = st.SaveWhatsAppLink(r.Context(), u.ID, status.Number, hashToken(code), time.Now().Add(10*time.Minute))
	}
	if err != nil {
		message := "whatsapp.unavailable"
		if errors.Is(err, store.ErrWhatsAppLinked) {
			message = "whatsapp.already_linked"
		} else {
			s.log.Warn("whatsapp: could not issue link")
		}
		s.flash(w, r, "profile", "err", message)
		s.redirect(w, r, whatsappProfile)
		return
	}
	link := url.URL{Scheme: "https", Host: "wa.me", Path: "/" + status.Number,
		RawQuery: url.Values{"text": {"/start " + code}}.Encode()}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	s.redirect(w, r, link.String())
}

func (s *Server) handleWhatsAppUnlink(w http.ResponseWriter, r *http.Request) {
	u, st := currentUser(r), s.getStore()
	if u == nil || st == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if err := st.UnlinkWhatsApp(r.Context(), u.ID); err != nil {
		s.log.Warn("whatsapp: could not unlink profile")
		s.flash(w, r, "profile", "err", "whatsapp.unavailable")
	} else {
		s.flash(w, r, "profile", "ok", "whatsapp.unlinked")
	}
	s.redirect(w, r, whatsappProfile)
}

func (s *Server) handleWhatsAppNotifications(w http.ResponseWriter, r *http.Request) {
	u, st, status := currentUser(r), s.getStore(), s.whatsapp.Status()
	if u == nil || st == nil || status.State != "connected" || status.Number == "" {
		s.flash(w, r, "profile", "err", "whatsapp.unavailable")
	} else if err := st.SetWhatsAppSubscriptions(r.Context(), u.ID, status.Number,
		r.PostFormValue("direct_messages") == "1", r.PostFormValue("new_books") == "1"); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.flash(w, r, "profile", "err", "whatsapp.link_required")
		} else {
			s.log.Warn("whatsapp: could not save notification preferences")
			s.flash(w, r, "profile", "err", "whatsapp.notify_error")
		}
	} else {
		s.flash(w, r, "profile", "ok", "whatsapp.notify_saved")
	}
	s.redirect(w, r, whatsappProfile)
}
