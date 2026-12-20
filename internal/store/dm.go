package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/iAHTOH/eopds/internal/platform/config"
)

// Личные сообщения (ЛС).
//
// Модель: диалог (dm_conversations) + участники (dm_participants) + сообщения
// (dm_messages). Для типа 'direct' у диалога ровно два участника.
//
// Время в PG — TIMESTAMPTZ, в SQLite — TEXT ISO-8601. Сравнения «когда
// прочитано» выполняются по unix-миллисекундам (dmMSExpr), наружу время
// отдаётся строками RFC3339 (createdAtExpr).

// Ограничения ЛС.
const (
	// DMMessageMaxLen — максимальная длина одного сообщения (символов).
	DMMessageMaxLen = 4000
	// DMPreviewLen — длина превью последнего сообщения в списке диалогов.
	DMPreviewLen = 120
)

// ErrDMNoRecipient — собеседник не выбран или совпадает с отправителем.
var ErrDMNoRecipient = errors.New("store: dm: no recipient")

// DMConversation — диалог в списке ЛС (глазами текущего пользователя).
type DMConversation struct {
	ID   int64
	Kind string // direct|group
	// PeerID/PeerName/PeerAvatar — собеседник (для direct).
	PeerID     int64
	PeerName   string
	PeerAvatar string
	// LastMessageAt — время последнего сообщения (RFC3339; "" — нет).
	LastMessageAt string
	// Preview — превью последнего сообщения.
	Preview string
	// LastFromMe — последнее сообщение отправлено текущим пользователем.
	LastFromMe bool
	// Unread — число непрочитанных сообщений у текущего пользователя.
	Unread int64
}

// DMMessage — сообщение диалога.
type DMMessage struct {
	ID             int64
	ConversationID int64
	SenderID       int64
	SenderName     string // имя для отображения
	SenderAvatar   string
	Body           string
	CreatedAt      string // RFC3339
	EditedAt       string // RFC3339 ("" — не редактировалось)
	// Mine — сообщение отправлено текущим пользователем.
	Mine bool
}

// DMConversationView — диалог с подробностями для страницы переписки.
type DMConversationView struct {
	ID           int64
	PeerID       int64
	PeerName     string
	PeerAvatar   string
	PeerVerified bool // адрес собеседника подтверждён
	MuteEmail    bool // письма о новых сообщениях отключены
}

// dmNowExpr — выражение «сейчас» для диалекта. В SQLite — с миллисекундами
// (strftime %f): секундная точность размывала границы «прочитано» и «срок
// уведомления» — сообщение и отметка могли попасть в одну секунду.
func (s *DBStore) dmNowExpr() string {
	if s.dialectIsPG() {
		return "now()"
	}
	return "strftime('%Y-%m-%d %H:%M:%f','now')"
}

// dmMSExpr — время в unix-миллисекундах (для сравнения отметок).
func (s *DBStore) dmMSExpr(col string) string {
	if s.dialectIsPG() {
		return "CAST(EXTRACT(EPOCH FROM " + col + ") * 1000 AS BIGINT)"
	}
	return "CAST(ROUND((julianday(" + col + ") - 2440587.5) * 86400000) AS INTEGER)"
}

// dmTimestamp превращает unix-миллисекунды в значение для записи в колонку
// времени: PG — time.Time, SQLite — строка ISO-8601.
func (s *DBStore) dmTimestamp(ms int64) any {
	t := time.UnixMilli(ms).UTC()
	if s.dialectIsPG() {
		return t
	}
	// Как DEFAULT в миграции (strftime('%Y-%m-%d %H:%M:%f','now')).
	// Миллисекунды сохраняем: иначе два сообщения в одну секунду
	// неразличимы, и свежее сообщение выглядит уже прочитанным.
	return t.Format("2006-01-02 15:04:05.000")
}

// trimRunes обрезает строку до n символов с многоточием.
func trimRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	rs := []rune(s)
	if len(rs) <= n {
		return s
	}
	return strings.TrimSpace(string(rs[:n])) + "…"
}

// DMUnreadCount — общее число непрочитанных сообщений пользователя
// (для бейджа в шапке). Скрытые пользователем диалоги не учитываются.
func (s *DBStore) DMUnreadCount(ctx context.Context, userID int64) (int64, error) {
	if userID <= 0 {
		return 0, nil
	}
	msgMS := s.dmMSExpr("m.created_at")
	readMS := "COALESCE(" + s.dmMSExpr("p.last_read_at") + ", 0)"
	q := fmt.Sprintf(
		"SELECT COUNT(*) FROM dm_messages m "+
			"JOIN dm_participants p ON p.conversation_id = m.conversation_id "+
			"WHERE p.user_id = %s AND p.hidden_at IS NULL AND m.sender_id <> p.user_id "+
			"AND m.deleted_at IS NULL AND %s > %s",
		s.ph(1), msgMS, readMS)
	var n int64
	if err := s.db.QueryRowContext(ctx, q, userID).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: dm unread: %w", err)
	}
	return n, nil
}

// DMListConversations — диалоги пользователя, последние сверху.
//
// Диалог скрыт («удалить у себя»), пока не пришло новое сообщение: тогда
// last_message_at становится больше hidden_at и диалог снова виден.
func (s *DBStore) DMListConversations(ctx context.Context, userID int64) ([]DMConversation, error) {
	if userID <= 0 {
		return nil, nil
	}
	// Параметров три (userID, userID, userID), плейсхолдеры нумеруются
	// подряд: PG не принимает «$2» без «$1», а у SQLite вместо нумерации — «?».
	me, meSub, meWhere := s.ph(1), s.ph(2), s.ph(3)
	q := fmt.Sprintf(
		"SELECT c.id, c.kind, COALESCE(p2.user_id, 0), "+
			"COALESCE(NULLIF(u.display_name, ''), u.username, ''), COALESCE(u.avatar, ''), "+
			"COALESCE(%s, ''), "+
			"COALESCE((SELECT m.body FROM dm_messages m "+
			"  WHERE m.conversation_id = c.id AND m.deleted_at IS NULL "+
			"  ORDER BY m.id DESC LIMIT 1), ''), "+
			"COALESCE((SELECT CASE WHEN m.sender_id = %s THEN 1 ELSE 0 END FROM dm_messages m "+
			"  WHERE m.conversation_id = c.id AND m.deleted_at IS NULL "+
			"  ORDER BY m.id DESC LIMIT 1), 0), "+
			"(SELECT COUNT(*) FROM dm_messages m "+
			"  WHERE m.conversation_id = c.id AND m.deleted_at IS NULL "+
			"  AND m.sender_id <> %s AND %s > COALESCE(%s, 0)) "+
			"FROM dm_participants p "+
			"JOIN dm_conversations c ON c.id = p.conversation_id "+
			"LEFT JOIN dm_participants p2 ON p2.conversation_id = c.id AND p2.user_id <> p.user_id "+
			"LEFT JOIN users u ON u.id = p2.user_id "+
			"WHERE p.user_id = %s "+
			"AND (p.hidden_at IS NULL OR COALESCE(c.last_message_at, c.created_at) > p.hidden_at) "+
			"ORDER BY c.last_message_at DESC, c.id DESC",
		s.createdAtExpr("c.last_message_at"),
		me, meSub,
		s.dmMSExpr("m.created_at"), s.dmMSExpr("p.last_read_at"),
		meWhere)
	rows, err := s.db.QueryContext(ctx, q, userID, userID, userID)
	if err != nil {
		return nil, fmt.Errorf("store: dm list: %w", err)
	}
	defer rows.Close()

	var out []DMConversation
	for rows.Next() {
		var c DMConversation
		var lastFromMe int
		if err := rows.Scan(&c.ID, &c.Kind, &c.PeerID, &c.PeerName, &c.PeerAvatar,
			&c.LastMessageAt, &c.Preview, &lastFromMe, &c.Unread); err != nil {
			return nil, fmt.Errorf("store: scan dm list: %w", err)
		}
		c.LastFromMe = lastFromMe != 0
		c.Preview = trimRunes(c.Preview, DMPreviewLen)
		out = append(out, c)
	}
	return out, rows.Err()
}

// verifiedExpr — выражение «адрес подтверждён» как 0/1 (одинаково для PG/SQLite).
func (s *DBStore) verifiedExpr(prefix string) string {
	return "CASE WHEN " + prefix + "email_verified_at IS NULL THEN 0 ELSE 1 END"
}

// DMConversationInfo — диалог глазами пользователя.
// ErrNotFound, если пользователь не участник диалога.
func (s *DBStore) DMConversationInfo(ctx context.Context, convID, userID int64) (DMConversationView, error) {
	if convID <= 0 || userID <= 0 {
		return DMConversationView{}, ErrNotFound
	}
	q := fmt.Sprintf(
		"SELECT c.id, COALESCE(p2.user_id, 0), "+
			"COALESCE(NULLIF(u.display_name, ''), u.username, ''), COALESCE(u.avatar, ''), "+
			"%s, p.mute_email "+
			"FROM dm_participants p "+
			"JOIN dm_conversations c ON c.id = p.conversation_id "+
			"LEFT JOIN dm_participants p2 ON p2.conversation_id = c.id AND p2.user_id <> p.user_id "+
			"LEFT JOIN users u ON u.id = p2.user_id "+
			"WHERE p.conversation_id = %s AND p.user_id = %s",
		s.verifiedExpr("u."), s.ph(1), s.ph(2))
	var v DMConversationView
	var verified, mute any
	err := s.db.QueryRowContext(ctx, q, convID, userID).Scan(
		&v.ID, &v.PeerID, &v.PeerName, &v.PeerAvatar, &verified, &mute)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return DMConversationView{}, ErrNotFound
		}
		return DMConversationView{}, fmt.Errorf("store: dm conversation: %w", err)
	}
	v.PeerVerified = asBool(verified)
	v.MuteEmail = asBool(mute)
	return v, nil
}

// DMMessages — сообщения диалога по возрастанию id.
// afterID > 0 — только новые (для опроса); limit — максимум строк.
func (s *DBStore) DMMessages(ctx context.Context, convID, userID, afterID int64, limit int) ([]DMMessage, error) {
	if convID <= 0 || userID <= 0 {
		return nil, ErrNotFound
	}
	// Посторонний не читает переписку.
	if _, err := s.DMConversationInfo(ctx, convID, userID); err != nil {
		return nil, err
	}
	if limit < 1 || limit > 500 {
		limit = 200
	}
	// Берём хвост переписки (последние limit сообщений) в хронологическом
	// порядке; afterID>0 — только новые после указанного.
	q := "SELECT * FROM (SELECT m.id, m.conversation_id, m.sender_id, " +
		"COALESCE(NULLIF(u.display_name, ''), u.username, ''), COALESCE(u.avatar, ''), " +
		"m.body, " + s.createdAtExpr("m.created_at") + ", COALESCE(" + s.createdAtExpr("m.edited_at") + ", '') " +
		"FROM dm_messages m LEFT JOIN users u ON u.id = m.sender_id " +
		"WHERE m.conversation_id = " + s.ph(1) + " AND m.deleted_at IS NULL AND m.id > " + s.ph(2) +
		" ORDER BY m.id DESC LIMIT " + s.ph(3) + ") t ORDER BY t.id"
	rows, err := s.db.QueryContext(ctx, q, convID, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("store: dm messages: %w", err)
	}
	defer rows.Close()

	var out []DMMessage
	for rows.Next() {
		var m DMMessage
		if err := rows.Scan(&m.ID, &m.ConversationID, &m.SenderID, &m.SenderName,
			&m.SenderAvatar, &m.Body, &m.CreatedAt, &m.EditedAt); err != nil {
			return nil, fmt.Errorf("store: scan dm message: %w", err)
		}
		m.Mine = m.SenderID == userID
		out = append(out, m)
	}
	return out, rows.Err()
}

// DMOpenWith открывает (или создаёт) диалог 1-на-1 и возвращает его id.
// Повторный вызов для той же пары возвращает тот же диалог.
func (s *DBStore) DMOpenWith(ctx context.Context, userID, peerID int64) (int64, error) {
	if userID <= 0 || peerID <= 0 || userID == peerID {
		return 0, ErrDMNoRecipient
	}
	q := fmt.Sprintf(
		"SELECT c.id FROM dm_conversations c "+
			"JOIN dm_participants a ON a.conversation_id = c.id AND a.user_id = %s "+
			"JOIN dm_participants b ON b.conversation_id = c.id AND b.user_id = %s "+
			"WHERE c.kind = 'direct' "+
			"AND (SELECT COUNT(*) FROM dm_participants p WHERE p.conversation_id = c.id) = 2 "+
			"LIMIT 1", s.ph(1), s.ph(2))
	var id int64
	err := s.db.QueryRowContext(ctx, q, userID, peerID).Scan(&id)
	if err == nil {
		// Диалог мог быть скрыт («удалить у себя») — показываем снова.
		uq := fmt.Sprintf("UPDATE dm_participants SET hidden_at = NULL "+
			"WHERE conversation_id = %s AND user_id = %s", s.ph(1), s.ph(2))
		_, _ = s.db.ExecContext(ctx, uq, id, userID)
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("store: dm find direct: %w", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("store: dm begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	cq := "INSERT INTO dm_conversations (kind) VALUES ('direct')"
	if s.dialectIsPG() {
		if err := tx.QueryRowContext(ctx, cq+" RETURNING id").Scan(&id); err != nil {
			return 0, fmt.Errorf("store: dm create conversation: %w", err)
		}
	} else {
		res, err := tx.ExecContext(ctx, cq)
		if err != nil {
			return 0, fmt.Errorf("store: dm create conversation: %w", err)
		}
		id, _ = res.LastInsertId()
	}
	pq := fmt.Sprintf("INSERT INTO dm_participants (conversation_id, user_id) VALUES (%s, %s)",
		s.ph(1), s.ph(2))
	for _, uid := range []int64{userID, peerID} {
		if _, err := tx.ExecContext(ctx, pq, id, uid); err != nil {
			return 0, fmt.Errorf("store: dm add participant: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: dm commit: %w", err)
	}
	return id, nil
}

// DMSend добавляет сообщение в диалог. Возвращает его id.
func (s *DBStore) DMSend(ctx context.Context, convID, userID int64, body string) (int64, error) {
	if convID <= 0 || userID <= 0 {
		return 0, ErrNotFound
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return 0, errors.New("store: dm: empty message")
	}
	if rs := []rune(body); len(rs) > DMMessageMaxLen {
		body = strings.TrimSpace(string(rs[:DMMessageMaxLen]))
	}
	if _, err := s.DMConversationInfo(ctx, convID, userID); err != nil {
		return 0, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("store: dm send begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Время сообщения и отметку прочтения отправителя записываем ОДНИМ
	// значением: чужие сообщения строго новее отметки, и ответ в ту же
	// миллисекунду не выглядит «уже прочитанным».
	// Монотонность: время не может быть меньше последнего сообщения диалога.
	// Часы хоста могут отставать от БД (или шаг вперёд даёт два сообщения в
	// одну миллисекунду), тогда чужой ответ не был бы «новее» отметки
	// прочтения. Поэтому берём max(now, last_message_at) и при равенстве
	// сдвигаем на миллисекунду вперёд. last_message_at трогает только DMSend,
	// сообщения не удаляются физически — опора не пропадает.
	sentMS := time.Now().UnixMilli()
	var lastMS sql.NullInt64
	lq := fmt.Sprintf("SELECT %s FROM dm_conversations WHERE id = %s",
		s.dmMSExpr("last_message_at"), s.ph(1))
	if err := tx.QueryRowContext(ctx, lq, convID).Scan(&lastMS); err != nil {
		return 0, fmt.Errorf("store: dm send clock: %w", err)
	}
	if lastMS.Valid && sentMS <= lastMS.Int64 {
		sentMS = lastMS.Int64 + 1
	}
	sentAt := s.dmTimestamp(sentMS)
	var id int64
	iq := fmt.Sprintf("INSERT INTO dm_messages (conversation_id, sender_id, body, created_at) "+
		"VALUES (%s, %s, %s, %s)", s.ph(1), s.ph(2), s.ph(3), s.ph(4))
	if s.dialectIsPG() {
		if err := tx.QueryRowContext(ctx, iq+" RETURNING id", convID, userID, body, sentAt).Scan(&id); err != nil {
			return 0, fmt.Errorf("store: dm send: %w", err)
		}
	} else {
		res, err := tx.ExecContext(ctx, iq, convID, userID, body, sentAt)
		if err != nil {
			return 0, fmt.Errorf("store: dm send: %w", err)
		}
		id, _ = res.LastInsertId()
	}

	uq := fmt.Sprintf("UPDATE dm_conversations SET last_message_at = %s WHERE id = %s",
		s.ph(1), s.ph(2))
	if _, err := tx.ExecContext(ctx, uq, sentAt, convID); err != nil {
		return 0, fmt.Errorf("store: dm touch conversation: %w", err)
	}
	// Отправитель прочитал своё сообщение; диалог у обоих снова виден:
	// у отправителя скрытие снимаем, у собеседника — тоже (новое сообщение
	// возвращает диалог в список).
	pu := fmt.Sprintf(
		"UPDATE dm_participants SET last_read_at = CASE WHEN user_id = %s THEN %s ELSE last_read_at END, "+
			"hidden_at = NULL WHERE conversation_id = %s",
		s.ph(1), s.ph(2), s.ph(3))
	if _, err := tx.ExecContext(ctx, pu, userID, sentAt, convID); err != nil {
		return 0, fmt.Errorf("store: dm participants update: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: dm send commit: %w", err)
	}
	return id, nil
}

// DMMarkRead отмечает диалог прочитанным по сообщение uptoID (0 — всё).
func (s *DBStore) DMMarkRead(ctx context.Context, convID, userID, uptoID int64) error {
	if convID <= 0 || userID <= 0 {
		return ErrNotFound
	}
	if _, err := s.DMConversationInfo(ctx, convID, userID); err != nil {
		return err
	}
	// Источник времени отметки: uptoID>0 — время указанного сообщения
	// (прочитано «по сообщение»), иначе — сейчас. Отметка не «отматывается».
	var q string
	var args []any
	if uptoID > 0 {
		var exists int
		if err := s.db.QueryRowContext(ctx,
			fmt.Sprintf("SELECT 1 FROM dm_messages WHERE id = %s AND conversation_id = %s",
				s.ph(1), s.ph(2)), uptoID, convID).Scan(&exists); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return fmt.Errorf("store: dm mark read: %w", err)
		}
		src := "(SELECT created_at FROM dm_messages WHERE id = " + s.ph(1) + ")"
		q = fmt.Sprintf(
			"UPDATE dm_participants SET last_read_at = CASE "+
				"WHEN last_read_at IS NULL OR last_read_at < %s THEN %s ELSE last_read_at END "+
				"WHERE conversation_id = %s AND user_id = %s",
			src, src, s.ph(2), s.ph(3))
		args = []any{uptoID, convID, userID}
	} else {
		// Отметка «прочитано всё» не может быть раньше последнего сообщения
		// диалога: точность «сейчас» в SQLite (dmNowExpr, ~10 мс) бывает
		// ниже точности created_at (dmTimestamp, 1 мс), и непрочитанное
		// «возвращалось». Берём max(сейчас, last_message_at) в Go (без
		// SQL-функций над временем) и пишем через dmTimestamp.
		nowMS := time.Now().UnixMilli()
		var lastRaw any
		lq := fmt.Sprintf("SELECT last_message_at FROM dm_conversations WHERE id = %s", s.ph(1))
		if err := s.db.QueryRowContext(ctx, lq, convID).Scan(&lastRaw); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("store: dm mark read last: %w", err)
		}
		best := s.dmTimestamp(nowMS)
		if lastRaw != nil {
			// last_message_at записан тем же dmTimestamp — сравниваем как
			// момент времени в диалекте и, если он позже now, используем его.
			var cmp int
			cq := fmt.Sprintf("SELECT CASE WHEN %s >= %s THEN 1 ELSE 0 END", s.ph(1), s.ph(2))
			if err := s.db.QueryRowContext(ctx, cq, lastRaw, s.dmTimestamp(nowMS)).Scan(&cmp); err != nil {
				return fmt.Errorf("store: dm mark read cmp: %w", err)
			}
			if cmp == 1 {
				best = lastRaw
			}
		}
		q = fmt.Sprintf(
			"UPDATE dm_participants SET last_read_at = CASE "+
				"WHEN last_read_at IS NULL OR last_read_at < %s THEN %s ELSE last_read_at END "+
				"WHERE conversation_id = %s AND user_id = %s",
			s.ph(1), s.ph(2), s.ph(3), s.ph(4))
		args = []any{best, best, convID, userID}
	}
	if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
		return fmt.Errorf("store: dm mark read: %w", err)
	}
	return nil
}

// DMHide скрывает диалог у пользователя («удалить у себя»).
func (s *DBStore) DMHide(ctx context.Context, convID, userID int64) error {
	if convID <= 0 || userID <= 0 {
		return ErrNotFound
	}
	q := fmt.Sprintf("UPDATE dm_participants SET hidden_at = %s WHERE conversation_id = %s AND user_id = %s",
		s.ph(1), s.ph(2), s.ph(3))
	res, err := s.db.ExecContext(ctx, q, s.dmTimestamp(time.Now().UnixMilli()), convID, userID)
	if err != nil {
		return fmt.Errorf("store: dm hide: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DMSetMuteEmail включает/выключает письма о новых сообщениях диалога.
func (s *DBStore) DMSetMuteEmail(ctx context.Context, convID, userID int64, mute bool) error {
	if convID <= 0 || userID <= 0 {
		return ErrNotFound
	}
	q := fmt.Sprintf("UPDATE dm_participants SET mute_email = %s WHERE conversation_id = %s AND user_id = %s",
		s.ph(1), s.ph(2), s.ph(3))
	res, err := s.db.ExecContext(ctx, q, mute, convID, userID)
	if err != nil {
		return fmt.Errorf("store: dm mute: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// insertPendingNotification добавляет в очередь письмо о новом ЛС, если для
// пары (пользователь, диалог) ещё нет неотправленного, и сообщает, добавлено
// ли оно. Уникальность обеспечивает частичный индекс
// dm_notifications_pending_uidx (WHERE sent_at IS NULL).
func (s *DBStore) insertPendingNotification(ctx context.Context, userID, convID int64, due any) (bool, error) {
	// Конфликт гасим условием NOT EXISTS, а не ON CONFLICT: уникальный индекс
	// частичный, и SQLite не сопоставляет его в ON CONFLICT без того же
	// условия.
	// В SELECT-части параметры 1..3, в подзапросе NOT EXISTS — 4 и 5.
	q := fmt.Sprintf("INSERT INTO dm_notifications (user_id, conversation_id, due_at) "+
		"SELECT %s, %s, %s WHERE NOT EXISTS ("+
		"SELECT 1 FROM dm_notifications WHERE user_id = %s AND conversation_id = %s AND channel = 'email' AND sent_at IS NULL)",
		s.ph(1), s.ph(2), s.ph(3), s.ph(4), s.ph(5))
	res, err := s.db.ExecContext(ctx, q, userID, convID, due, userID, convID)
	if err != nil {
		return false, fmt.Errorf("store: dm notification: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, nil
	}
	return n > 0, nil
}

// DMAddNotification планирует письмо о непрочитанных ЛС с задержкой delay.
// Повторный вызов для той же пары (пользователь, диалог) дубль не создаёт:
// срок у уже стоящего в очереди письма не отодвигается вперёд, но может
// быть приближен (если новое сообщение требует письма раньше).
func (s *DBStore) DMAddNotification(ctx context.Context, userID, convID int64, delay time.Duration) error {
	if userID <= 0 || convID <= 0 {
		return nil
	}
	due := s.dmTimestamp(time.Now().Add(delay).UnixMilli())
	inserted, err := s.insertPendingNotification(ctx, userID, convID, due)
	if err != nil {
		return err
	}
	if !inserted {
		// Уведомление уже в очереди; если его срок ещё не наступил, а новое
		// письмо нужно раньше — сдвигаем срок вперёд (раньше due).
		upd := fmt.Sprintf("UPDATE dm_notifications SET due_at = %s "+
			"WHERE user_id = %s AND conversation_id = %s AND channel = 'email' AND sent_at IS NULL AND due_at > %s",
			s.ph(1), s.ph(2), s.ph(3), s.ph(4))
		if _, err := s.db.ExecContext(ctx, upd, due, userID, convID, due); err != nil {
			return fmt.Errorf("store: dm notification update: %w", err)
		}
	}
	return nil
}

// DMDueNotification — элемент очереди писем о новых ЛС.
type DMDueNotification struct {
	ID             int64
	UserID         int64
	ConversationID int64
	Email          string // адрес получателя ("" — нет)
	UserName       string // имя получателя
	PeerName       string // имя собеседника
	Count          int64  // непрочитанных сообщений
	Preview        string // превью последнего сообщения
	Lang           string // язык письма (pref_lang; "" — по умолчанию)
	TelegramID     int64
	WhatsAppChat   string
}

// DMDueNotifications возвращает готовые к отправке письма о ЛС.
// Диалоги с отключёнными письмами и скрытые получателем пропускаются.
func (s *DBStore) DMDueNotifications(ctx context.Context, limit int) ([]DMDueNotification, error) {
	return s.dmDueNotifications(ctx, limit, "email", "")
}

func (s *DBStore) DMDueTelegramNotifications(ctx context.Context, limit int) ([]DMDueNotification, error) {
	return s.dmDueNotifications(ctx, limit, "telegram", "")
}

func (s *DBStore) DMDueWhatsAppNotifications(ctx context.Context, bot string, limit int) ([]DMDueNotification, error) {
	return s.dmDueNotifications(ctx, limit, "whatsapp", bot)
}

func (s *DBStore) dmDueNotifications(ctx context.Context, limit int, channel, bot string) ([]DMDueNotification, error) {
	if limit <= 0 {
		limit = 50
	}
	// Параметры в запрос подставляются только из констант/чисел (noArgQuery):
	// у драйвера SQLite позиционные «?» в склеенных JOIN-подзапросах иногда
	// связываются не по порядку, из-за чего выборка молча пустеет.
	telegramID, whatsappID, join, condition := "0", "''", "", "n.channel = 'email'"
	var args []any
	switch channel {
	case "telegram":
		telegramID = "t.telegram_id"
		join = ` JOIN telegram_accounts t ON t.user_id = n.user_id AND t.telegram_id IS NOT NULL
			JOIN user_subscriptions su ON su.user_id = n.user_id AND su.kind = 'telegram_dm' `
		condition = "n.channel = 'telegram' AND u.is_active AND NOT u.must_change_password"
	case "whatsapp":
		whatsappID = "w.chat_id"
		join = ` JOIN whatsapp_accounts w ON w.user_id = n.user_id AND w.chat_id IS NOT NULL
			JOIN user_subscriptions su ON su.user_id = n.user_id AND su.kind = 'whatsapp_dm' `
		condition = "n.channel = 'whatsapp' AND u.is_active AND NOT u.must_change_password AND w.bot_number = " + s.ph(1)
		args = append(args, bot)
	}
	q := "SELECT n.id, n.user_id, n.conversation_id, COALESCE(u.email, ''), " +
		"COALESCE(NULLIF(u.display_name, ''), u.username, ''), u.pref_lang, " +
		"COALESCE(NULLIF(pu.display_name, ''), pu.username, ''), " +
		"(SELECT COUNT(*) FROM dm_messages m WHERE m.conversation_id = n.conversation_id " +
		"  AND m.deleted_at IS NULL AND m.sender_id <> n.user_id AND " +
		"  " + s.dmMSExpr("m.created_at") + " > COALESCE(" + s.dmMSExpr("p.last_read_at") + ", 0)), " +
		"COALESCE((SELECT m.body FROM dm_messages m WHERE m.conversation_id = n.conversation_id " +
		"  AND m.deleted_at IS NULL ORDER BY m.id DESC LIMIT 1), ''), " + telegramID + ", " + whatsappID + " " +
		"FROM dm_notifications n " +
		"JOIN dm_participants p ON p.conversation_id = n.conversation_id AND p.user_id = n.user_id " +
		"LEFT JOIN users u ON u.id = n.user_id " +
		"LEFT JOIN dm_participants p2 ON p2.conversation_id = n.conversation_id AND p2.user_id <> n.user_id " +
		"LEFT JOIN users pu ON pu.id = p2.user_id " +
		join + "WHERE " + condition + " AND n.sent_at IS NULL AND " + s.dmMSExpr("n.due_at") + " <= " + s.dmMSExpr(s.dmNowExpr()) +
		" AND p.mute_email = " + s.boolFalse() + " AND p.hidden_at IS NULL " +
		// Письмо нужно только при непрочитанном: Count — число чужих сообщений
		// после отметки прочтения. Прочитанное не отправляем (и запись в
		// очереди помечается закрытой вызывающей стороной).
		" AND EXISTS (SELECT 1 FROM dm_messages m2 WHERE m2.conversation_id = n.conversation_id " +
		"  AND m2.deleted_at IS NULL AND m2.sender_id <> n.user_id AND " +
		"  " + s.dmMSExpr("m2.created_at") + " > COALESCE(" + s.dmMSExpr("p.last_read_at") + ", 0)) " +
		"ORDER BY n.due_at LIMIT " + strconv.Itoa(limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: dm due notifications: %w", err)
	}
	defer rows.Close()

	var out []DMDueNotification
	for rows.Next() {
		var n DMDueNotification
		if err := rows.Scan(&n.ID, &n.UserID, &n.ConversationID, &n.Email,
			&n.UserName, &n.Lang, &n.PeerName, &n.Count, &n.Preview, &n.TelegramID, &n.WhatsAppChat); err != nil {
			return nil, fmt.Errorf("store: scan dm notification: %w", err)
		}
		n.Preview = trimRunes(n.Preview, DMPreviewLen)
		out = append(out, n)
	}
	return out, rows.Err()
}

// DMMarkNotificationSent закрывает запись очереди. Пустой errorText —
// письмо отправлено; иначе — текст ошибки (повтор не делается).
func (s *DBStore) DMMarkNotificationSent(ctx context.Context, id int64, errorText string) error {
	if id <= 0 {
		return nil
	}
	var errArg any
	if e := strings.TrimSpace(errorText); e != "" {
		errArg = trimRunes(e, 300)
	}
	q := fmt.Sprintf("UPDATE dm_notifications SET sent_at = %s, error = %s WHERE id = %s",
		s.ph(1), s.ph(2), s.ph(3))
	if _, err := s.db.ExecContext(ctx, q, s.dmTimestamp(time.Now().UnixMilli()), errArg, id); err != nil {
		return fmt.Errorf("store: dm mark notification: %w", err)
	}
	return nil
}

// boolFalse возвращает литерал «ложь» для диалекта.
func (s *DBStore) boolFalse() string {
	if s.kind == config.DBSQLite {
		return "0"
	}
	return "FALSE"
}
