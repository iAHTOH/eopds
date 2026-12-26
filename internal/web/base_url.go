package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/iAHTOH/eopds/internal/store"
)

// Keep the original key so installed servers retain their public address.
const settingBaseURL = "mail.public_url"

func normalizePublicURL(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	// Пробелы внутри адреса — почти всегда след Copy/Paste с переносами.
	if len(v) > 2048 || strings.ContainsAny(v, " \t\r\n#") {
		return "", errPublicURLBad
	}
	u, err := url.Parse(v)
	if err != nil {
		return "", errPublicURLBad
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", errPublicURLBad
	}
	if u.Hostname() == "" || u.User != nil {
		return "", errPublicURLBad
	}
	// Query и fragment в базовом адресе не имеют смысла — считаем ошибкой,
	// чтобы не собрать потом битую ссылку.
	if u.ForceQuery || u.RawQuery != "" {
		return "", errPublicURLBad
	}
	u.Scheme = scheme
	return strings.TrimRight(u.String(), "/"), nil
}

var errPublicURLBad = errors.New("invalid base URL")

// configuredBaseURL returns the administrator's public address, when set.
// Адрес берётся только из доверенной конфигурации/настроек и проверяется
// normalizePublicURL; заголовки запроса (Host, X-Forwarded-Host) не
// используются, чтобы нельзя было подменить ссылки в письмах.
func (s *Server) configuredBaseURL(ctx context.Context, st store.Store) string {
	if s.cfg.DemoMode {
		v, err := normalizePublicURL(s.cfg.DemoBaseURL)
		if err != nil {
			return ""
		}
		return v
	}
	if st == nil {
		return ""
	}
	v, err := st.GetSetting(ctx, settingBaseURL)
	if err != nil {
		return ""
	}
	normalized, err := normalizePublicURL(v)
	if err != nil {
		return ""
	}
	return normalized
}

// requestBaseURL возвращает публичный базовый адрес для ссылок в письмах и
// интерфейсе. Если администратор не задал его, возвращается пустая строка:
// использовать Host из запроса для внешних ссылок небезопасно (Host Header
// Injection). Вызывающие стороны формируют относительный путь.
func (s *Server) requestBaseURL(r *http.Request) string {
	if r == nil {
		return ""
	}
	return s.configuredBaseURL(r.Context(), s.getStore())
}

func (s *Server) handleSaveBaseURL(w http.ResponseWriter, r *http.Request) {
	back := s.brandingBack(r, "base-url")
	st := s.getStore()
	if st == nil {
		http.Error(w, "no store", http.StatusServiceUnavailable)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	value, err := normalizePublicURL(r.PostFormValue("public_url"))
	if err != nil {
		s.flash(w, r, "base-url", "err", "general.base_url_invalid")
		s.redirect(w, r, back)
		return
	}
	u := currentUser(r)
	if err := st.SetSetting(r.Context(), settingBaseURL, value, u.ID); err != nil {
		s.log.Error("settings: save base URL", "err", err)
		s.flash(w, r, "base-url", "err", "general.base_url_failed")
		s.redirect(w, r, back)
		return
	}
	s.logEventUser(r.Context(), u, store.EventInfo, "settings.base_url", nil)
	s.flash(w, r, "base-url", "ok", "general.base_url_saved")
	s.redirect(w, r, back)
}
