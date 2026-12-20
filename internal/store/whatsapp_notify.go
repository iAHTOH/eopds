package store

import (
	"context"
	"database/sql"
	"time"
)

const (
	SubscriptionWhatsAppDM       = "whatsapp_dm"
	SubscriptionWhatsAppNewBooks = "whatsapp_new_books"
)

func (s *DBStore) removeWhatsAppLinkData(ctx context.Context, tx *sql.Tx, userID int64) error {
	for _, query := range []string{
		"DELETE FROM whatsapp_addresses WHERE user_id = ",
		"DELETE FROM user_subscriptions WHERE kind IN ('whatsapp_dm', 'whatsapp_new_books') AND user_id = ",
		"DELETE FROM dm_notifications WHERE channel = 'whatsapp' AND sent_at IS NULL AND user_id = ",
	} {
		if _, err := tx.ExecContext(ctx, query+s.ph(1), userID); err != nil {
			return err
		}
	}
	return nil
}

func (s *DBStore) DMAddWhatsAppNotification(ctx context.Context, userID, convID int64, delay time.Duration) error {
	q := s.bind(`INSERT INTO dm_notifications (user_id, conversation_id, due_at, channel)
		SELECT s.user_id, %s, %s, 'whatsapp' FROM user_subscriptions s
		JOIN whatsapp_accounts w ON w.user_id = s.user_id AND w.chat_id IS NOT NULL
		WHERE s.kind = 'whatsapp_dm' AND s.user_id = %s ON CONFLICT DO NOTHING`, 3)
	_, err := s.db.ExecContext(ctx, q, convID, s.dmTimestamp(time.Now().Add(delay).UnixMilli()), userID)
	return err
}

type WhatsAppDigestRecipient struct {
	UserID, LastNotifiedMS int64
	Chat, Lang             string
}

func (s *DBStore) WhatsAppDigestRecipients(ctx context.Context, bot string, cutoff int64) ([]WhatsAppDigestRecipient, error) {
	q := s.bind(`SELECT u.id, w.chat_id, s.last_notified_ms, u.pref_lang
		FROM user_subscriptions s JOIN users u ON u.id = s.user_id JOIN whatsapp_accounts w ON w.user_id = u.id
		WHERE s.kind = 'whatsapp_new_books' AND u.is_active AND NOT u.must_change_password
		AND w.chat_id IS NOT NULL AND w.bot_number = %s AND s.last_notified_ms <= %s ORDER BY s.last_notified_ms, u.id`, 2)
	rows, err := s.db.QueryContext(ctx, q, bot, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var recipients []WhatsAppDigestRecipient
	for rows.Next() {
		var r WhatsAppDigestRecipient
		if err := rows.Scan(&r.UserID, &r.Chat, &r.LastNotifiedMS, &r.Lang); err != nil {
			return nil, err
		}
		recipients = append(recipients, r)
	}
	return recipients, rows.Err()
}

func (s *DBStore) MarkWhatsAppDigest(ctx context.Context, recipient WhatsAppDigestRecipient, nowMS int64) error {
	q := s.bind(`UPDATE user_subscriptions SET last_notified_ms = %s
		WHERE user_id = %s AND kind = 'whatsapp_new_books' AND last_notified_ms = %s`, 3)
	_, err := s.db.ExecContext(ctx, q, nowMS, recipient.UserID, recipient.LastNotifiedMS)
	return err
}
