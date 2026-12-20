package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

var ErrTelegramLinked = errors.New("store: Telegram is already linked")

// TelegramID возвращает идентификатор привязанного аккаунта.
func (s *DBStore) TelegramID(ctx context.Context, userID int64) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx,
		"SELECT telegram_id FROM telegram_accounts WHERE user_id = "+s.ph(1)+" AND telegram_id IS NOT NULL", userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return id, err
}

// SaveTelegramLink заменяет предыдущую ссылку, пока аккаунт не привязан.
func (s *DBStore) SaveTelegramLink(ctx context.Context, userID int64, hash string, expiresAt time.Time) error {
	q := s.bind(`INSERT INTO telegram_accounts (user_id, link_hash, link_expires_ms)
	VALUES (%s, %s, %s)
	ON CONFLICT (user_id) DO UPDATE SET link_hash = EXCLUDED.link_hash, link_expires_ms = EXCLUDED.link_expires_ms
	WHERE telegram_accounts.telegram_id IS NULL`, 3)
	res, err := s.db.ExecContext(ctx, q, userID, hash, expiresAt.UnixMilli())
	if err != nil {
		return fmt.Errorf("store: save Telegram link: %w", err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrTelegramLinked
	}
	return err
}

// ClaimTelegramLink одновременно привязывает Telegram и погашает ссылку.
func (s *DBStore) ClaimTelegramLink(ctx context.Context, telegramID int64, hash string) error {
	q := s.bind(`UPDATE telegram_accounts SET telegram_id = %s, link_hash = NULL, link_expires_ms = 0
	WHERE link_hash = %s AND link_expires_ms > %s AND telegram_id IS NULL
	AND EXISTS (SELECT 1 FROM users WHERE id = telegram_accounts.user_id AND is_active AND NOT must_change_password)
	AND NOT EXISTS (SELECT 1 FROM telegram_accounts AS linked WHERE linked.telegram_id = %s)`, 4)
	res, err := s.db.ExecContext(ctx, q, telegramID, hash, time.Now().UnixMilli(), telegramID)
	if err != nil {
		return fmt.Errorf("store: claim Telegram link: %w", err)
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// UnlinkTelegram removes the link, its pending token and notification opt-ins.
func (s *DBStore) UnlinkTelegram(ctx context.Context, userID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, query := range []string{
		"DELETE FROM telegram_accounts WHERE user_id = ",
		"DELETE FROM user_subscriptions WHERE kind IN ('telegram_dm', 'telegram_new_books') AND user_id = ",
		"DELETE FROM dm_notifications WHERE channel = 'telegram' AND sent_at IS NULL AND user_id = ",
	} {
		if _, err := tx.ExecContext(ctx, query+s.ph(1), userID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// TelegramUser перечитывает текущие права привязанного пользователя.
func (s *DBStore) TelegramUser(ctx context.Context, telegramID int64) (*User, error) {
	q := "SELECT " + s.userSelectCols() + " FROM users WHERE is_active AND NOT must_change_password" +
		" AND id = (SELECT user_id FROM telegram_accounts WHERE telegram_id = " + s.ph(1) + ")"
	user, err := scanUser(s.db.QueryRowContext(ctx, q, telegramID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return user, err
}
