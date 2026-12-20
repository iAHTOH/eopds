package web

import (
	"context"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/iAHTOH/eopds/internal/comms/telegram"
	"github.com/iAHTOH/eopds/internal/store"
)

type telegramAPI interface {
	Username(context.Context) (string, error)
	Updates(context.Context, int64) ([]telegram.Update, error)
	SendMessage(context.Context, int64, string, []telegram.Button) error
	AnswerCallback(context.Context, string) error
	SendDocument(context.Context, int64, string, io.Reader, int64) error
}

var telegramUsernamePattern = regexp.MustCompile(`^[A-Za-z0-9_]{1,32}$`)

// StartTelegram loads the configuration and owns the poller's process lifetime.
func (s *Server) StartTelegram(ctx context.Context) func() {
	s.telegramMu.Lock()
	defer s.telegramMu.Unlock()
	s.telegramCtx = ctx
	token := s.telegramEnvToken()
	if st := s.getStore(); token == "" && st != nil {
		var err error
		token, err = storedTelegramToken(ctx, st)
		if err != nil {
			s.log.Warn("telegram: read bot settings", "err", err)
		}
	}
	if token != "" {
		s.replaceTelegramLocked(s.newTelegramClient(token), "")
	}
	return s.StopTelegram
}

func (s *Server) StopTelegram() {
	s.telegramMu.Lock()
	defer s.telegramMu.Unlock()
	s.telegramCtx = nil
	s.replaceTelegramLocked(nil, "")
}

// replaceTelegramLocked waits for the old poller before starting another.
func (s *Server) replaceTelegramLocked(api telegramAPI, name string) {
	if s.stopTelegram != nil {
		s.stopTelegram()
		s.stopTelegram = nil
	}
	configured := api != nil && s.telegramCtx != nil
	s.mu.Lock()
	s.telegramConfigured = configured
	s.telegramUsername = ""
	s.mu.Unlock()
	if !configured {
		return
	}
	ctx, cancel := context.WithCancel(s.telegramCtx)
	done := make(chan struct{})
	s.stopTelegram = func() { cancel(); <-done }
	go func() {
		defer close(done)
		s.runTelegram(ctx, api, name)
	}()
}

func (s *Server) runTelegram(ctx context.Context, api telegramAPI, name string) {
	defer func() {
		s.mu.Lock()
		s.telegramUsername = ""
		s.telegramDelivery = nil
		s.telegramDeliveryCtx = nil
		s.mu.Unlock()
	}()
	for name == "" && ctx.Err() == nil {
		username, err := api.Username(ctx)
		if err == nil {
			if !telegramUsernamePattern.MatchString(username) {
				s.log.Warn("telegram: API returned an invalid bot username")
				return
			}
			name = username
			break
		}
		if !s.telegramRetry(ctx, err) {
			return
		}
	}
	if ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	s.telegramUsername = name
	s.telegramDelivery = api
	s.telegramDeliveryCtx = ctx
	s.mu.Unlock()
	s.log.Info("telegram: bot started", "username", name)

	var offset int64
	for ctx.Err() == nil {
		updates, err := api.Updates(ctx, offset)
		if err != nil {
			if !s.telegramRetry(ctx, err) {
				return
			}
			continue
		}
		for _, update := range updates {
			if update.ID < offset {
				continue
			}
			if err := s.handleTelegramUpdate(ctx, api, update); err != nil && ctx.Err() == nil {
				s.log.Warn("telegram: handle update", "err", err)
			}
			offset = update.ID + 1
			if ctx.Err() != nil {
				return
			}
		}
	}
}

func (s *Server) telegramRetry(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	s.log.Warn("telegram: poll", "err", err)
	delay := 10 * time.Second
	var apiErr *telegram.APIError
	if errors.As(err, &apiErr) {
		if apiErr.Code == 401 || apiErr.Code == 404 {
			return false
		}
		delay = max(delay, apiErr.RetryAfter)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (s *Server) telegramStatus() (configured bool, username string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.telegramConfigured, s.telegramUsername
}

func (s *Server) handleTelegramUpdate(ctx context.Context, api telegramAPI, update telegram.Update) error {
	var chat telegram.Chat
	var sender telegram.User
	var command, argument string
	var bookID int64
	switch {
	case update.Callback != nil && update.Callback.Message != nil:
		callback := update.Callback
		chat, sender = callback.Message.Chat, callback.From
		if chat.Type != "private" || sender.ID <= 0 {
			return nil
		}
		_ = api.AnswerCallback(ctx, callback.ID)
		rawID, ok := strings.CutPrefix(callback.Data, "book:")
		if !ok {
			return nil
		}
		bookID, _ = strconv.ParseInt(rawID, 10, 64)
		if bookID <= 0 {
			return nil
		}
	case update.Message != nil && update.Message.From != nil:
		msg := update.Message
		chat, sender = msg.Chat, *msg.From
		if chat.Type != "private" || sender.ID <= 0 || strings.TrimSpace(msg.Text) == "" {
			return nil
		}
		command, argument = telegramCommand(msg.Text)
	default:
		return nil
	}

	lang, _, _ := strings.Cut(sender.LanguageCode, "-")
	tr := s.i18n.Translator(strings.ToLower(lang))
	st := s.getStore()
	if st == nil {
		return api.SendMessage(ctx, chat.ID, tr("telegram.unavailable"), nil)
	}
	if command == "/start" && argument != "" {
		return s.claimTelegramLink(ctx, api, st, chat.ID, sender.ID, argument, tr)
	}

	u, err := st.TelegramUser(ctx, sender.ID)
	if errors.Is(err, store.ErrNotFound) {
		text := tr("telegram.link_required")
		if base := s.mailPublicURL(ctx, st); base != "" {
			text += "\n" + base + "/settings/profile#telegram"
		}
		return api.SendMessage(ctx, chat.ID, text, nil)
	}
	if err != nil {
		s.log.Warn("telegram: load account", "err", err)
		return api.SendMessage(ctx, chat.ID, tr("telegram.unavailable"), nil)
	}
	if u.PrefLang != "" {
		tr = s.i18n.Translator(u.PrefLang)
	}
	if bookID != 0 {
		return s.sendTelegramBook(ctx, api, st, u, chat.ID, bookID, tr)
	}
	return s.searchTelegramBooks(ctx, api, st, chat.ID, command, argument, tr)
}

func telegramCommand(text string) (string, string) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/") {
		return "", text
	}
	fields := strings.Fields(text)
	command, _, _ := strings.Cut(strings.ToLower(fields[0]), "@")
	return command, strings.Join(fields[1:], " ")
}

func (s *Server) claimTelegramLink(ctx context.Context, api telegramAPI, st store.Store, chatID, telegramID int64, code string, tr func(string) string) error {
	message := "telegram.link_invalid"
	if len(code) == 43 { // 32 случайных байта в base64url
		err := st.ClaimTelegramLink(ctx, telegramID, hashToken(code))
		if err == nil {
			message = "telegram.linked_help"
		} else if !errors.Is(err, store.ErrNotFound) {
			s.log.Warn("telegram: claim link", "err", err)
			message = "telegram.unavailable"
		}
	}
	return api.SendMessage(ctx, chatID, tr(message), nil)
}

func (s *Server) searchTelegramBooks(ctx context.Context, api telegramAPI, st store.Store, chatID int64, command, query string, tr func(string) string) error {
	by := "title"
	switch command {
	case "", "/search":
	case "/author":
		by = "author"
	case "/series":
		by = "series"
	default:
		return api.SendMessage(ctx, chatID, tr("telegram.help"), nil)
	}
	if length := len([]rune(query)); length < 2 || length > 120 {
		return api.SendMessage(ctx, chatID, tr("telegram.search_length"), nil)
	}
	books, err := st.SuggestBooks(ctx, query, by, 8)
	if err != nil {
		s.log.Warn("telegram: search", "err", err)
		return api.SendMessage(ctx, chatID, tr("telegram.unavailable"), nil)
	}
	if len(books) == 0 {
		return api.SendMessage(ctx, chatID, tr("telegram.no_results"), nil)
	}

	buttons := make([]telegram.Button, 0, len(books))
	for _, book := range books {
		title := bookTitle(book)
		if len(book.Authors) != 0 {
			title += " — " + book.Authors[0].Name
		}
		buttons = append(buttons, telegram.Button{
			Text: trimText(title, 64), Data: "book:" + strconv.FormatInt(book.ID, 10),
		})
	}
	return api.SendMessage(ctx, chatID, tr("telegram.choose_book"), buttons)
}

func (s *Server) sendTelegramBook(ctx context.Context, api telegramAPI, st store.Store, u *store.User, chatID, bookID int64, tr func(string) string) error {
	book, err := st.GetBook(ctx, bookID)
	if err != nil {
		return api.SendMessage(ctx, chatID, tr("telegram.file_unavailable"), nil)
	}
	if !mayDownloadBook(u, book) {
		return api.SendMessage(ctx, chatID, tr("lib.restricted_denied"), nil)
	}
	src, err := st.BookFile(ctx, bookID)
	if err != nil {
		return api.SendMessage(ctx, chatID, tr("telegram.file_unavailable"), nil)
	}
	defer src.Reader.Close()

	name := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '/' || r == '\\' {
			return '_'
		}
		return r
	}, trimText(bookTitle(book), 120)+"."+book.Format)
	if err := api.SendDocument(ctx, chatID, name, src.Reader, src.Size); err != nil {
		if errors.Is(err, telegram.ErrDocumentTooLarge) {
			text := tr("telegram.too_large")
			if base := s.mailPublicURL(ctx, st); base != "" {
				text += "\n" + base + "/library/book/" + strconv.FormatInt(bookID, 10)
			}
			return api.SendMessage(ctx, chatID, text, nil)
		}
		s.log.Warn("telegram: send book", "book", bookID, "err", err)
		return api.SendMessage(ctx, chatID, tr("telegram.file_unavailable"), nil)
	}
	if err := st.AddToShelf(ctx, u.ID, bookID); err != nil {
		s.log.Warn("telegram: add to shelf", "book", bookID, "err", err)
	}
	s.recordDownload(context.WithValue(ctx, userCtxKey, u), book, book.Format)
	return nil
}
