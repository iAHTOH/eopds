package store

import (
	"context"
	"time"
)

const (
	SubscriptionTelegramDM       = "telegram_dm"
	SubscriptionTelegramNewBooks = "telegram_new_books"
)

// SetTelegramSubscriptions applies both choices to a linked account atomically.
func (s *DBStore) SetTelegramSubscriptions(ctx context.Context, userID int64, dm, newBooks bool) error {
	return s.setChatSubscriptions(ctx, userID, "telegram", "telegram_accounts", "telegram_id IS NOT NULL", nil, dm, newBooks)
}

func (s *DBStore) SetWhatsAppSubscriptions(ctx context.Context, userID int64, bot string, dm, newBooks bool) error {
	return s.setChatSubscriptions(ctx, userID, "whatsapp", "whatsapp_accounts",
		"chat_id IS NOT NULL AND bot_number = "+s.ph(2), []any{bot}, dm, newBooks)
}

func (s *DBStore) setChatSubscriptions(ctx context.Context, userID int64, channel, table, condition string, args []any, dm, newBooks bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Lock the link against unlinking while saving the choices (also acquires
	// the SQLite write lock before reading any state).
	res, err := tx.ExecContext(ctx, "UPDATE "+table+" SET user_id = user_id WHERE user_id = "+s.ph(1)+" AND "+condition,
		append([]any{userID}, args...)...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	for _, option := range []struct {
		kind string
		on   bool
	}{{channel + "_dm", dm}, {channel + "_new_books", newBooks}} {
		if option.on {
			q := s.bind(`INSERT INTO user_subscriptions (user_id, kind, last_notified_ms) VALUES (%s, %s, %s)
				ON CONFLICT DO NOTHING`, 3)
			_, err = tx.ExecContext(ctx, q, userID, option.kind, NowMS())
		} else {
			q := s.bind("DELETE FROM user_subscriptions WHERE user_id = %s AND kind = %s", 2)
			_, err = tx.ExecContext(ctx, q, userID, option.kind)
		}
		if err != nil {
			return err
		}
	}
	if !dm {
		q := s.bind(`DELETE FROM dm_notifications WHERE channel = %s AND sent_at IS NULL AND user_id = %s`, 2)
		if _, err := tx.ExecContext(ctx, q, channel, userID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DMAddTelegramNotification schedules only for an active opt-in and link.
func (s *DBStore) DMAddTelegramNotification(ctx context.Context, userID, convID int64, delay time.Duration) error {
	q := s.bind(`INSERT INTO dm_notifications (user_id, conversation_id, due_at, channel)
		SELECT s.user_id, %s, %s, 'telegram' FROM user_subscriptions s
		JOIN telegram_accounts t ON t.user_id = s.user_id AND t.telegram_id IS NOT NULL
		WHERE s.kind = 'telegram_dm' AND s.user_id = %s ON CONFLICT DO NOTHING`, 3)
	_, err := s.db.ExecContext(ctx, q, convID, s.dmTimestamp(time.Now().Add(delay).UnixMilli()), userID)
	return err
}

type TelegramDigestRecipient struct {
	UserID, TelegramID, LastNotifiedMS int64
	Lang                               string
}

func (s *DBStore) TelegramDigestRecipients(ctx context.Context, cutoff int64) ([]TelegramDigestRecipient, error) {
	q := `SELECT u.id, t.telegram_id, s.last_notified_ms, u.pref_lang
		FROM user_subscriptions s JOIN users u ON u.id = s.user_id JOIN telegram_accounts t ON t.user_id = u.id
		WHERE s.kind = 'telegram_new_books' AND u.is_active AND NOT u.must_change_password
		AND t.telegram_id IS NOT NULL AND s.last_notified_ms <= ` + s.ph(1) + ` ORDER BY s.last_notified_ms, u.id`
	rows, err := s.db.QueryContext(ctx, q, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var recipients []TelegramDigestRecipient
	for rows.Next() {
		var r TelegramDigestRecipient
		if err := rows.Scan(&r.UserID, &r.TelegramID, &r.LastNotifiedMS, &r.Lang); err != nil {
			return nil, err
		}
		recipients = append(recipients, r)
	}
	return recipients, rows.Err()
}

func (s *DBStore) MarkTelegramDigest(ctx context.Context, recipient TelegramDigestRecipient, nowMS int64) error {
	q := s.bind(`UPDATE user_subscriptions SET last_notified_ms = %s
		WHERE user_id = %s AND kind = 'telegram_new_books' AND last_notified_ms = %s`, 3)
	_, err := s.db.ExecContext(ctx, q, nowMS, recipient.UserID, recipient.LastNotifiedMS)
	return err
}
