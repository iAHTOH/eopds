package web

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/iAHTOH/eopds/internal/comms/whatsapp"
	"github.com/iAHTOH/eopds/internal/store"
)

type chatDigestRecipient struct {
	UserID, LastNotifiedMS int64
	address                string
	Lang                   string
}

type chatNotifier struct {
	channel string
	direct  func(context.Context, int) ([]store.DMDueNotification, error)
	address func(store.DMDueNotification) string
	digests func(context.Context, int64) ([]chatDigestRecipient, error)
	advance func(context.Context, chatDigestRecipient, int64) error
	send    func(context.Context, string, string) error
}

func (n chatNotifier) sendText(ctx context.Context, address, text string) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return n.send(ctx, address, text)
}

// Ограничение частоты рассылки: на 429 Telegram отвечает retry_after.
// Сколько раз подряд пробуем одному получателю и сколько максимум ждём
// внутри одного круга. Если просят подождать дольше, круг прерывается, а
// следующий тик повторит попытку: держать остальных получателей часами
// незачем. Меньше секунды не ждём — retry_after в Telegram целый.
const (
	chatSendAttempts = 3
	chatMinRetryWait = time.Second
	chatMaxRetryWait = 60 * time.Second
)

// sendChatText отправляет сообщение получателю, дожидаясь снятия
// ограничения частоты: подождав retry_after, повторяет отправку этому же
// адресату, не прерывая круг рассылки. Ошибки, кроме 429, возвращаются
// сразу; последняя ошибка 429 возвращается, если попытки исчерпаны или
// ждать предложено дольше chatMaxRetryWait.
func (s *Server) sendChatText(ctx context.Context, delivery chatNotifier, address, text string) error {
	for attempt := 1; ; attempt++ {
		err := delivery.sendText(ctx, address, text)
		if err == nil || !telegramRateLimited(err) || attempt >= chatSendAttempts {
			return err
		}
		wait := telegramRetryAfter(err)
		if wait < chatMinRetryWait {
			wait = chatMinRetryWait
		}
		if wait > chatMaxRetryWait {
			return err
		}
		s.log.Info("chat: рассылка ждёт снятия ограничения частоты",
			"channel", delivery.channel, "ждать", wait.String(), "попытка", attempt)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (s *Server) sendChatNotifications(ctx context.Context, st store.Store, delivery chatNotifier) int {
	base := strings.TrimRight(s.configuredBaseURL(ctx, st), "/")
	return s.sendChatDMs(ctx, st, delivery, base) + s.sendChatDigests(ctx, st, delivery, base)
}

func (s *Server) sendChatDMs(ctx context.Context, st store.Store, delivery chatNotifier, base string) int {
	items, err := delivery.direct(ctx, 50)
	if err != nil {
		s.log.Warn("chat: DM queue", "channel", delivery.channel, "err", err)
		return 0
	}
	sent := 0
	for _, item := range items {
		if ctx.Err() != nil {
			break
		}
		tr := s.i18n.Translator(item.Lang)
		text := fmt.Sprintf(tr("telegram.notify_dm_text"), trimText(item.PeerName, 100), item.Count)
		if base != "" {
			text += "\n" + base + "/messages/" + strconv.FormatInt(item.ConversationID, 10)
		}
		err := s.sendChatText(ctx, delivery, delivery.address(item), text)
		if err != nil && !telegramNotificationsBlocked(err) {
			s.log.Warn("chat: send DM notification", "channel", delivery.channel, "err", err)
			if telegramRateLimited(err) || errors.Is(err, whatsapp.ErrOffline) {
				break
			}
			continue
		}
		var deliveryError string
		if err != nil {
			deliveryError = err.Error()
		} else {
			sent++
		}
		if err := st.DMMarkNotificationSent(ctx, item.ID, deliveryError); err != nil {
			s.log.Warn("chat: close DM notification", "channel", delivery.channel, "err", err)
		}
	}
	return sent
}

func (s *Server) sendChatDigests(ctx context.Context, st store.Store, delivery chatNotifier, base string) int {
	interval := settingInt(ctx, st, newBooksIntervalKey, newBooksDefaultHours)
	period := settingInt(ctx, st, newBooksPeriodKey, newBooksDefaultPeriod)
	now := time.Now().UTC()
	recipients, err := delivery.digests(ctx, now.Add(-time.Duration(interval)*time.Hour).UnixMilli())
	if err != nil {
		s.log.Warn("chat: digest recipients", "channel", delivery.channel, "err", err)
		return 0
	}
	sent := 0
	var lastSince int64 = -1
	var books []store.LibraryBook
	for _, recipient := range recipients {
		if ctx.Err() != nil {
			break
		}
		since := max(recipient.LastNotifiedMS, now.AddDate(0, 0, -period).UnixMilli()) / 1000 * 1000
		if since != lastSince {
			books, err = st.BooksAddedSince(ctx, since, newBooksShown+1)
			if err != nil {
				s.log.Warn("chat: read digest books", "channel", delivery.channel, "err", err)
				break
			}
			lastSince = since
		}
		if len(books) > 0 {
			tr := s.i18n.Translator(recipient.Lang)
			var text strings.Builder
			text.WriteString(tr("telegram.notify_books_text"))
			for _, book := range books[:min(len(books), newBooksShown)] {
				text.WriteString("\n• " + trimText(bookTitle(book), 150))
			}
			if len(books) > newBooksShown {
				text.WriteString("\n" + tr("telegram.notify_books_more"))
			}
			if base != "" {
				text.WriteString("\n" + base + "/library/new")
			}
			err := s.sendChatText(ctx, delivery, recipient.address, text.String())
			if err != nil && !telegramNotificationsBlocked(err) {
				s.log.Warn("chat: send new books digest", "channel", delivery.channel, "err", err)
				if telegramRateLimited(err) || errors.Is(err, whatsapp.ErrOffline) {
					break
				}
				continue
			}
			if err == nil {
				sent++
			}
		}
		if err := delivery.advance(ctx, recipient, now.UnixMilli()); err != nil {
			s.log.Warn("chat: save digest timestamp", "channel", delivery.channel, "err", err)
		}
	}
	return sent
}
