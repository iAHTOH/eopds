package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var ErrWhatsAppLinked = errors.New("store: WhatsApp is already linked")

func (s *DBStore) WhatsAppLink(ctx context.Context, userID int64) (string, error) {
	var bot string
	err := s.db.QueryRowContext(ctx, `SELECT bot_number FROM whatsapp_accounts
		WHERE chat_id IS NOT NULL AND user_id = `+s.ph(1), userID).Scan(&bot)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return bot, err
}

func (s *DBStore) SaveWhatsAppLink(ctx context.Context, userID int64, bot, hash string, expires time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// An existing link is scoped to the paired number. A new bot requires fresh consent.
	q := s.bind(`DELETE FROM whatsapp_accounts WHERE user_id = %s AND bot_number <> %s`, 2)
	res, err := tx.ExecContext(ctx, q, userID, bot)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 0 {
		if err := s.removeWhatsAppLinkData(ctx, tx, userID); err != nil {
			return err
		}
	}
	q = s.bind(`INSERT INTO whatsapp_accounts (user_id, bot_number, link_hash, link_expires_ms)
		VALUES (%s, %s, %s, %s) ON CONFLICT (user_id) DO UPDATE
		SET link_hash = excluded.link_hash, link_expires_ms = excluded.link_expires_ms
		WHERE whatsapp_accounts.chat_id IS NULL`, 4)
	res, err = tx.ExecContext(ctx, q, userID, bot, hash, expires.UnixMilli())
	if err != nil {
		return err
	}
	n, err = res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrWhatsAppLinked
	}
	return tx.Commit()
}

// ClaimWhatsAppLink atomically consumes a code and reserves both WhatsApp
// addresses when the service supplies a phone ID and a linked ID (LID).
func (s *DBStore) ClaimWhatsAppLink(ctx context.Context, bot, chat, sender, alt, hash string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	q := s.bind(`UPDATE whatsapp_accounts SET chat_id = %s, link_hash = NULL, link_expires_ms = 0
		WHERE bot_number = %s AND link_hash = %s AND link_expires_ms > %s AND chat_id IS NULL
		AND EXISTS (SELECT 1 FROM users WHERE id = whatsapp_accounts.user_id AND is_active AND NOT must_change_password)
		RETURNING user_id`, 4)
	var userID int64
	err = tx.QueryRowContext(ctx, q, chat, bot, hash, time.Now().UnixMilli()).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	q = s.bind(`INSERT INTO whatsapp_addresses (bot_number, address, user_id)
		VALUES (%s, %s, %s) ON CONFLICT DO NOTHING`, 3)
	for i, addr := range []string{sender, alt, chat} {
		if addr == "" || (i > 0 && addr == sender) || (i > 1 && addr == alt) {
			continue
		}
		res, err := tx.ExecContext(ctx, q, bot, addr, userID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return ErrNotFound
		}
	}
	return tx.Commit()
}

func (s *DBStore) WhatsAppUser(ctx context.Context, bot, sender, alt string) (*User, error) {
	q := s.bind(`SELECT `+s.userSelectCols()+` FROM users WHERE is_active AND NOT must_change_password
		AND id IN (SELECT w.user_id FROM whatsapp_addresses a JOIN whatsapp_accounts w
			ON w.user_id = a.user_id AND w.bot_number = a.bot_number
			WHERE w.chat_id IS NOT NULL AND a.bot_number = %s AND a.address IN (%s, %s))
		LIMIT 2`, 3)
	rows, err := s.db.QueryContext(ctx, q, bot, sender, alt)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, ErrNotFound
	}
	user, err := scanUser(rows)
	if err != nil {
		return nil, err
	}
	if rows.Next() {
		// A user must resolve to one EOPDS account even when both addresses are known.
		return nil, ErrNotFound
	}
	return user, rows.Err()
}

func (s *DBStore) UnlinkWhatsApp(ctx context.Context, userID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM whatsapp_accounts WHERE user_id = "+s.ph(1), userID); err != nil {
		return err
	}
	if err := s.removeWhatsAppLinkData(ctx, tx, userID); err != nil {
		return err
	}
	return tx.Commit()
}
