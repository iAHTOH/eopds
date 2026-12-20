package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/iAHTOH/eopds/internal/comms/telegram"
	"github.com/iAHTOH/eopds/internal/store"
)

func (s *Server) sendTelegramNotifications(ctx context.Context, st store.Store) int {
	s.mu.RLock()
	api, botCtx := s.telegramDelivery, s.telegramDeliveryCtx
	s.mu.RUnlock()
	if api == nil || botCtx.Err() != nil {
		return 0
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(botCtx, cancel)
	defer stop()
	base := strings.TrimRight(s.mailPublicURL(ctx, st), "/")
	return s.sendTelegramDMs(ctx, st, api, base) + s.sendTelegramDigests(ctx, st, api, base)
}

func (s *Server) sendTelegramDMs(ctx context.Context, st store.Store, api telegramAPI, base string) int {
	items, err := st.DMDueTelegramNotifications(ctx, 50)
	if err != nil {
		s.log.Warn("telegram: DM queue", "err", err)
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
		err := sendTelegramNotification(ctx, api, item.TelegramID, text)
		if err != nil && !telegramNotificationsBlocked(err) {
			s.log.Warn("telegram: send DM notification", "err", err)
			if telegramRateLimited(err) {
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
			s.log.Warn("telegram: close DM notification", "err", err)
		}
	}
	return sent
}

func (s *Server) sendTelegramDigests(ctx context.Context, st store.Store, api telegramAPI, base string) int {
	interval := settingInt(ctx, st, newBooksIntervalKey, newBooksDefaultHours)
	period := settingInt(ctx, st, newBooksPeriodKey, newBooksDefaultPeriod)
	now := time.Now().UTC()
	recipients, err := st.TelegramDigestRecipients(ctx, now.Add(-time.Duration(interval)*time.Hour).UnixMilli())
	if err != nil {
		s.log.Warn("telegram: digest recipients", "err", err)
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
				s.log.Warn("telegram: read digest books", "err", err)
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
			err := sendTelegramNotification(ctx, api, recipient.TelegramID, text.String())
			if err != nil && !telegramNotificationsBlocked(err) {
				s.log.Warn("telegram: send new books digest", "err", err)
				if telegramRateLimited(err) {
					break
				}
				continue
			}
			if err == nil {
				sent++
			}
		}
		if err := st.MarkTelegramDigest(ctx, recipient, now.UnixMilli()); err != nil {
			s.log.Warn("telegram: save digest timestamp", "err", err)
		}
	}
	return sent
}

func sendTelegramNotification(ctx context.Context, api telegramAPI, id int64, text string) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return api.SendMessage(ctx, id, text, nil)
}

func telegramNotificationsBlocked(err error) bool {
	var apiErr *telegram.APIError
	return errors.As(err, &apiErr) && apiErr.Code == http.StatusForbidden
}

func telegramRateLimited(err error) bool {
	var apiErr *telegram.APIError
	return errors.As(err, &apiErr) && apiErr.Code == http.StatusTooManyRequests
}
