package web

import (
	"context"

	"github.com/iAHTOH/eopds/internal/store"
)

func (s *Server) sendWhatsAppNotifications(ctx context.Context, st store.Store) int {
	status := s.whatsapp.Status()
	if status.State != "connected" || status.Number == "" {
		return 0
	}
	bot := status.Number
	return s.sendChatNotifications(ctx, st, chatNotifier{
		channel: "whatsapp",
		direct: func(ctx context.Context, limit int) ([]store.DMDueNotification, error) {
			return st.DMDueWhatsAppNotifications(ctx, bot, limit)
		},
		address: func(item store.DMDueNotification) string { return item.WhatsAppChat },
		digests: func(ctx context.Context, cutoff int64) ([]chatDigestRecipient, error) {
			items, err := st.WhatsAppDigestRecipients(ctx, bot, cutoff)
			list := make([]chatDigestRecipient, 0, len(items))
			for _, item := range items {
				list = append(list, chatDigestRecipient{UserID: item.UserID, LastNotifiedMS: item.LastNotifiedMS, address: item.Chat, Lang: item.Lang})
			}
			return list, err
		},
		advance: func(ctx context.Context, item chatDigestRecipient, ts int64) error {
			return st.MarkWhatsAppDigest(ctx, store.WhatsAppDigestRecipient{UserID: item.UserID, LastNotifiedMS: item.LastNotifiedMS}, ts)
		},
		send: func(ctx context.Context, address, text string) error {
			return s.whatsapp.SendText(ctx, bot, address, text)
		},
	})
}
