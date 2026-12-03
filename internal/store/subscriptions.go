package store

import (
	"context"
	"fmt"
	"strconv"
	"time"
)

// Подписки пользователя на уведомления по e-mail.
//
// Хранятся отдельной таблицей user_subscriptions (а не флагом в users), чтобы
// новые подписки не требовали изменения таблицы пользователей.
// Сейчас используется одна: SubscriptionNewBooks — письмо о новых
// поступлениях библиотеки.

// SubscriptionNewBooks — подписка «сообщать о новых поступлениях».
const SubscriptionNewBooks = "new_books"

// SubscriptionRecipient — пользователь, которому можно отправить сводку.
type SubscriptionRecipient struct {
	UserID int64
	Email  string
	Name   string // имя для приветствия
	Lang   string // pref_lang ("" — по умолчанию)
}

// SetSubscription включает (on=true) или выключает подписку пользователя.
func (s *DBStore) SetSubscription(ctx context.Context, userID int64, kind string, on bool) error {
	if userID <= 0 || kind == "" {
		return fmt.Errorf("store: subscription: bad args")
	}
	if !on {
		q := fmt.Sprintf("DELETE FROM user_subscriptions WHERE user_id = %s AND kind = %s",
			s.ph(1), s.ph(2))
		if _, err := s.db.ExecContext(ctx, q, userID, kind); err != nil {
			return fmt.Errorf("store: unsubscribe: %w", err)
		}
		return nil
	}
	q := fmt.Sprintf("INSERT INTO user_subscriptions (user_id, kind) VALUES (%s, %s) "+
		"ON CONFLICT (user_id, kind) DO NOTHING", s.ph(1), s.ph(2))
	if _, err := s.db.ExecContext(ctx, q, userID, kind); err != nil {
		return fmt.Errorf("store: subscribe: %w", err)
	}
	return nil
}

// GetSubscriptions возвращает множество включённых подписок пользователя.
func (s *DBStore) GetSubscriptions(ctx context.Context, userID int64) (map[string]bool, error) {
	out := make(map[string]bool)
	if userID <= 0 {
		return out, nil
	}
	q := fmt.Sprintf("SELECT kind FROM user_subscriptions WHERE user_id = %s", s.ph(1))
	rows, err := s.db.QueryContext(ctx, q, userID)
	if err != nil {
		return nil, fmt.Errorf("store: subscriptions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, fmt.Errorf("store: scan subscription: %w", err)
		}
		out[k] = true
	}
	return out, rows.Err()
}

// SubscriptionRecipients возвращает активных пользователей с подтверждённым
// адресом и включённой подпиской kind — получателей сводки.
func (s *DBStore) SubscriptionRecipients(ctx context.Context, kind string) ([]SubscriptionRecipient, error) {
	q := fmt.Sprintf(
		"SELECT u.id, u.email, COALESCE(NULLIF(u.display_name, ''), u.username, ''), u.pref_lang "+
			"FROM user_subscriptions s JOIN users u ON u.id = s.user_id "+
			"WHERE s.kind = %s AND u.is_active = %s AND u.email_verified_at IS NOT NULL "+
			"AND COALESCE(u.email, '') <> '' ORDER BY u.id",
		s.ph(1), s.boolTrue())
	rows, err := s.db.QueryContext(ctx, q, kind)
	if err != nil {
		return nil, fmt.Errorf("store: subscription recipients: %w", err)
	}
	defer rows.Close()
	var out []SubscriptionRecipient
	for rows.Next() {
		var r SubscriptionRecipient
		if err := rows.Scan(&r.UserID, &r.Email, &r.Name, &r.Lang); err != nil {
			return nil, fmt.Errorf("store: scan recipient: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// BooksAddedSince возвращает книги, добавленные в библиотеку после момента
// since (unix ms), сначала новые. Удалённые книги (avail = 0) не попадают.
//
// Книги в одном импорте могут иметь одинаковый added_at (точность — секунда в
// SQLite), поэтому в выборке за тот же момент захватывается и секунда since:
// иначе книги, добавленные сразу после отметки, терялись бы.
func (s *DBStore) BooksAddedSince(ctx context.Context, since int64, limit int) ([]LibraryBook, error) {
	if limit <= 0 {
		limit = 20
	}
	// since/limit подставляются как проверенные числа (без параметров), а
	// время — в формате колонки: PG принимает строку времени, SQLite хранит
	// ISO-8601. Позиционные параметры в склеенных выражениях SQLite ведут
	// себя неочевидно, поэтому их здесь избегаем.
	bound := time.UnixMilli(since).UTC().Format("2006-01-02T15:04:05Z")
	q := "SELECT id, title, format, size_bytes, lang, docdate, annotation, path, filename " +
		"FROM books WHERE avail <> 0 AND " + s.dmMSExpr("added_at") + " >= " +
		s.dmMSExpr("'"+bound+"'") + " ORDER BY added_at DESC, id DESC LIMIT " + strconv.Itoa(limit)
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("store: books added since: %w", err)
	}
	defer rows.Close()

	var items []LibraryBook
	for rows.Next() {
		var b LibraryBook
		if err := rows.Scan(&b.ID, &b.Title, &b.Format, &b.SizeBytes, &b.Lang,
			&b.DocDate, &b.Annotation, &b.Path, &b.Filename); err != nil {
			return nil, fmt.Errorf("store: scan book: %w", err)
		}
		items = append(items, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.fillBookRelations(ctx, items); err != nil {
		return nil, err
	}
	return items, nil
}

// NowMS — текущее время в unix-миллисекундах.
func NowMS() int64 { return time.Now().UTC().UnixMilli() }
