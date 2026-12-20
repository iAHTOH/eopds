package web

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/iAHTOH/eopds/internal/comms/whatsapp"
	"github.com/iAHTOH/eopds/internal/store"
)

type whatsappBot interface {
	Start(context.Context)
	Stop()
	Pair() error
	Logout(context.Context) error
	Status() whatsapp.Status
	SendText(context.Context, string, string, string) error
	SendDocument(context.Context, string, string, string, string, io.Reader, int64) error
}

func (s *Server) StartWhatsApp(ctx context.Context) func() {
	s.whatsapp.Start(ctx)
	return s.whatsapp.Stop
}

func (s *Server) StopWhatsApp() { s.whatsapp.Stop() }

func (s *Server) handleWhatsAppMessage(ctx context.Context, msg whatsapp.Message) {
	st := s.getStore()
	if st == nil || msg.Bot == "" || (msg.Chat != msg.Sender && msg.Chat != msg.Alternate) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if err := s.replyWhatsApp(ctx, st, msg); err != nil && ctx.Err() == nil {
		s.log.Warn("whatsapp: could not deliver response", "err", err)
	}
}

func (s *Server) replyWhatsApp(ctx context.Context, st store.Store, msg whatsapp.Message) error {
	command, argument := chatCommand(msg.Text)
	reply := func(ctx context.Context, text string) error { return s.whatsapp.SendText(ctx, msg.Bot, msg.Chat, text) }
	tr := s.i18n.Translator("ru")
	if command == "/start" && argument != "" {
		if len(argument) != 43 {
			return reply(ctx, tr("whatsapp.link_invalid"))
		}
		err := st.ClaimWhatsAppLink(ctx, msg.Bot, msg.Chat, msg.Sender, msg.Alternate, hashToken(argument))
		if errors.Is(err, store.ErrNotFound) {
			return reply(ctx, tr("whatsapp.link_invalid"))
		}
		if err != nil {
			s.log.Warn("whatsapp: failed to link account")
			return reply(ctx, tr("whatsapp.unavailable"))
		}
		if user, err := st.WhatsAppUser(ctx, msg.Bot, msg.Sender, msg.Alternate); err == nil && user.PrefLang != "" {
			tr = s.i18n.Translator(user.PrefLang)
		}
		return reply(ctx, tr("whatsapp.linked")+"\n"+tr("whatsapp.help"))
	}
	user, err := st.WhatsAppUser(ctx, msg.Bot, msg.Sender, msg.Alternate)
	if errors.Is(err, store.ErrNotFound) {
		if command == "/start" || command == "/help" {
			text := tr("whatsapp.link_required")
			if base := s.configuredBaseURL(ctx, st); base != "" {
				text += "\n" + base + "/settings/profile#whatsapp"
			}
			return reply(ctx, text)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if user.PrefLang != "" {
		tr = s.i18n.Translator(user.PrefLang)
	}
	if command == "/book" {
		id, _ := strconv.ParseInt(argument, 10, 64)
		if id <= 0 {
			return reply(ctx, tr("whatsapp.help"))
		}
		return s.sendChatBook(ctx, st, user, id, tr, chatBookDelivery{
			channel: "whatsapp", message: reply, tooLarge: whatsapp.ErrDocumentTooLarge, oversizeKey: "whatsapp.too_large",
			document: func(ctx context.Context, name, mime string, file io.Reader, size int64) error {
				return s.whatsapp.SendDocument(ctx, msg.Bot, msg.Chat, name, mime, file, size)
			},
		})
	}
	by := chatSearchField(command)
	if by == "" {
		return reply(ctx, tr("whatsapp.help"))
	}
	if length := utf8.RuneCountInString(argument); length < 2 || length > 120 {
		return reply(ctx, tr("telegram.search_length"))
	}
	books, err := st.SuggestBooks(ctx, argument, by, 8)
	if err != nil {
		s.log.Warn("whatsapp: search failed", "err", err)
		return reply(ctx, tr("whatsapp.unavailable"))
	}
	if len(books) == 0 {
		return reply(ctx, tr("telegram.no_results"))
	}
	var text strings.Builder
	text.WriteString(tr("whatsapp.choose_book"))
	for _, book := range books {
		label := strings.Join(strings.Fields(chatBookLabel(book)), " ")
		text.WriteString("\n\n" + trimText(label, 120) + "\n/book " + strconv.FormatInt(book.ID, 10))
	}
	return reply(ctx, text.String())
}
