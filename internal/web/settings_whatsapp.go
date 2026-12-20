package web

import (
	"context"
	"net/http"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

func (s *Server) handleWhatsAppStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.whatsapp.Status())
}

func (s *Server) handleWhatsAppQR(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	status := s.whatsapp.Status()
	if status.State != "qr" || status.QR == "" {
		http.NotFound(w, r)
		return
	}
	png, err := qrcode.Encode(status.QR, qrcode.Medium, 320)
	if err != nil {
		http.Error(w, "QR unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(png)
}

func (s *Server) handleWhatsAppSetup(w http.ResponseWriter, r *http.Request) {
	if !s.requireInstalled(w, r) {
		return
	}
	var err error
	switch r.PostFormValue("action") {
	case "pair":
		err = s.whatsapp.Pair()
	case "logout":
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		err = s.whatsapp.Logout(ctx)
		cancel()
	default:
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	if err != nil {
		s.log.Warn("whatsapp: admin action failed", "err", err)
		s.flash(w, r, "whatsapp", "err", "whatsapp.admin.error")
	}
	s.redirect(w, r, "/settings?sec=whatsapp")
}
