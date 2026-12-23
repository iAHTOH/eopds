package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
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
	return s.sendChatNotifications(ctx, st, chatNotifier{
		channel: "telegram",
		direct:  st.DMDueTelegramNotifications,
		address: func(item store.DMDueNotification) string { return strconv.FormatInt(item.TelegramID, 10) },
		digests: func(ctx context.Context, cutoff int64) ([]chatDigestRecipient, error) {
			items, err := st.TelegramDigestRecipients(ctx, cutoff)
			list := make([]chatDigestRecipient, 0, len(items))
			for _, item := range items {
				list = append(list, chatDigestRecipient{item.UserID, item.LastNotifiedMS, strconv.FormatInt(item.TelegramID, 10), item.Lang})
			}
			return list, err
		},
		advance: func(ctx context.Context, item chatDigestRecipient, ts int64) error {
			return st.MarkTelegramDigest(ctx, store.TelegramDigestRecipient{UserID: item.UserID, LastNotifiedMS: item.LastNotifiedMS}, ts)
		},
		send: func(ctx context.Context, address, text string) error {
			id, err := strconv.ParseInt(address, 10, 64)
			if err != nil {
				return err
			}
			return api.SendMessage(ctx, id, text, nil)
		},
	})
}

func telegramNotificationsBlocked(err error) bool {
	var apiErr *telegram.APIError
	return errors.As(err, &apiErr) && apiErr.Code == http.StatusForbidden
}

func telegramRateLimited(err error) bool {
	var apiErr *telegram.APIError
	return errors.As(err, &apiErr) && apiErr.Code == http.StatusTooManyRequests
}

// telegramRetryAfter достаёт из ответа 429 задержку, которую просит
// Telegram (поле retry_after, в секундах). Ноль — если её не назвали.
func telegramRetryAfter(err error) time.Duration {
	var apiErr *telegram.APIError
	if errors.As(err, &apiErr) {
		return apiErr.RetryAfter
	}
	return 0
}
