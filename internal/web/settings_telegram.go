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
	configured, name := s.telegramStatus()
	env := s.telegramEnvToken() != ""
	data["TelegramUsername"] = name
	data["TelegramManagedByEnv"] = env
	data["TelegramConfigured"] = configured
	tokenSet := env
	if !env && st != nil {
		token, err := storedTelegramToken(r.Context(), st)
		if err != nil {
			s.log.Warn("telegram: read bot settings", "err", err)
		} else {
			tokenSet = token != ""
		}
	}
	data["TelegramTokenSet"] = tokenSet
	state := "off"
	switch {
	case name != "":
		state = "running"
	case tokenSet && configured:
		state = "starting"
	case tokenSet:
		state = "pending"
	}
	data["TelegramState"] = state
	if u := currentUser(r); u != nil && st != nil {
		if _, err := st.TelegramID(r.Context(), u.ID); err == nil {
			data["TelegramTestLinked"] = true
		} else if !errors.Is(err, store.ErrNotFound) {
			s.log.Warn("telegram: admin link state", "err", err)
		}
	}
}

// handleTestTelegram отправляет тестовое сообщение в Telegram администратора
// (POST /settings/telegram/test).
func (s *Server) handleTestTelegram(w http.ResponseWriter, r *http.Request) {
	feedback := func(kind, key string) {
		s.flash(w, r, "telegram", kind, key)
		s.redirect(w, r, "/settings?sec=telegram")
	}
	st := s.getStore()
	u := currentUser(r)
	if st == nil || u == nil {
		feedback("err", "telegram.test_failed")
		return
	}
	api := s.telegramDeliveryClient()
	if api == nil {
		feedback("err", "telegram.test_unavailable")
		return
	}
	chatID, err := st.TelegramID(r.Context(), u.ID)
	if errors.Is(err, store.ErrNotFound) {
		feedback("err", "telegram.test_not_linked")
		return
	}
	if err != nil {
		s.log.Warn("telegram: test message chat", "err", err)
		feedback("err", "telegram.test_failed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	tr := s.i18n.Translator(resolveLangFor(r, u))
	if err := api.SendMessage(ctx, chatID, tr("telegram.test_message"), nil); err != nil {
		s.log.Warn("telegram: test message", "err", err)
		feedback("err", "telegram.test_failed")
		return
	}
	s.log.Info("telegram: test message sent", "user", u.Username)
	feedback("ok", "telegram.test_sent")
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
