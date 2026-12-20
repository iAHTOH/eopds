package web

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/iAHTOH/eopds/internal/comms/telegram"
	"github.com/iAHTOH/eopds/internal/store"
)

const telegramTokenKey = "telegram.bot_token"

var telegramTokenPattern = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)

func storedTelegramToken(ctx context.Context, st store.Store) (string, error) {
	token, err := st.GetSetting(ctx, telegramTokenKey)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return token, err
}

func (s *Server) telegramEnvToken() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.TelegramBotToken
}

func (s *Server) telegramSettingsData(r *http.Request, data map[string]any, st store.Store) {
	_, name := s.telegramStatus()
	env := s.telegramEnvToken() != ""
	data["TelegramUsername"] = name
	data["TelegramManagedByEnv"] = env
	if env {
		data["TelegramTokenSet"] = true
		return
	}
	token, err := storedTelegramToken(r.Context(), st)
	if err != nil {
		s.log.Warn("telegram: read bot settings", "err", err)
		return
	}
	data["TelegramTokenSet"] = token != ""
}

func (s *Server) handleSaveTelegram(w http.ResponseWriter, r *http.Request) {
	feedback := func(kind, key string) {
		s.flash(w, r, "telegram", kind, key)
		s.redirect(w, r, "/settings?sec=telegram")
	}
	if s.telegramEnvToken() != "" {
		feedback("err", "telegram.admin.env")
		return
	}
	st := s.getStore()
	if st == nil || r.ParseForm() != nil {
		feedback("err", "telegram.admin.save_error")
		return
	}

	var token, name string
	var api telegramAPI
	message := "telegram.admin.disabled"
	if r.PostFormValue("disable") != "1" {
		token = strings.TrimSpace(r.PostFormValue("token"))
		if len(token) > 256 || !telegramTokenPattern.MatchString(token) {
			feedback("err", "telegram.admin.invalid_token")
			return
		}
		api = s.newTelegramClient(token)
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		var err error
		name, err = api.Username(ctx)
		cancel()
		if err != nil {
			var apiErr *telegram.APIError
			if errors.As(err, &apiErr) && (apiErr.Code == http.StatusUnauthorized || apiErr.Code == http.StatusNotFound) {
				feedback("err", "telegram.admin.invalid_token")
			} else {
				feedback("err", "telegram.admin.check_error")
			}
			return
		}
		if !telegramUsernamePattern.MatchString(name) {
			feedback("err", "telegram.admin.check_error")
			return
		}
		message = "telegram.admin.saved"
	}

	// Serialize persistence with poller replacement so concurrent saves keep
	// the stored token and the running bot in sync.
	s.telegramMu.Lock()
	err := st.SetSetting(r.Context(), telegramTokenKey, token, currentUser(r).ID)
	if err == nil {
		s.replaceTelegramLocked(api, name)
	}
	s.telegramMu.Unlock()
	if err != nil {
		s.log.Warn("telegram: save bot settings failed")
		feedback("err", "telegram.admin.save_error")
		return
	}
	feedback("ok", message)
}
