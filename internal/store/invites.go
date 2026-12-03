package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/iAHTOH/eopds/internal/platform/config"
)

// Invite — приглашение в библиотеку по e-mail.
//
// Хранится только хеш токена (как у email_tokens); сам токен — в письме.
// По ссылке из письма получатель сам задаёт логин и пароль.
type Invite struct {
	ID          string
	Email       string
	Role        string
	TokenHash   string
	ExpiresAt   int64 // unix ms (0 — бессрочно)
	AcceptedAt  int64 // unix ms (0 — не принято)
	CreatedByID int64
}

// ErrInviteNotFound — приглашение не найдено/истекло/уже использовано.
var ErrInviteNotFound = errors.New("store: invite not found")

// newInviteID генерирует идентификатор приглашения.
func newInviteID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("inv-%d", time.Now().UnixNano())
	}
	return "inv-" + base64.RawURLEncoding.EncodeToString(b)
}

// CreateInvite сохраняет новое приглашение (только хеш токена), возвращает id.
func (s *DBStore) CreateInvite(ctx context.Context, inv Invite) (string, error) {
	email := strings.TrimSpace(inv.Email)
	if email == "" {
		return "", errors.New("store: empty invite email")
	}
	if inv.Role == "" {
		inv.Role = "reader"
	}
	if inv.ID == "" {
		inv.ID = newInviteID()
	}
	var expiresArg any
	if inv.ExpiresAt > 0 {
		t := time.UnixMilli(inv.ExpiresAt).UTC()
		if s.kind == config.DBSQLite {
			expiresArg = t.Format("2006-01-02T15:04:05Z")
		} else {
			expiresArg = t
		}
	}
	var byArg any
	if inv.CreatedByID > 0 {
		byArg = inv.CreatedByID
	}
	q := fmt.Sprintf("INSERT INTO invites (id, email, role, token, expires_at, created_by_id) "+
		"VALUES (%s, %s, %s, %s, %s, %s)",
		s.ph(1), s.ph(2), s.ph(3), s.ph(4), s.ph(5), s.ph(6))
	if _, err := s.db.ExecContext(ctx, q, inv.ID, email, inv.Role, inv.TokenHash, expiresArg, byArg); err != nil {
		return "", fmt.Errorf("store: create invite: %w", err)
	}
	return inv.ID, nil
}

// GetInviteByHash ищет действующее приглашение (не истекло, не принято) по
// хешу токена. ErrInviteNotFound — если нет.
func (s *DBStore) GetInviteByHash(ctx context.Context, tokenHash string) (Invite, error) {
	selectExpires := "COALESCE(CAST(expires_at AS TEXT), '')"
	selectAccepted := "COALESCE(CAST(accepted_at AS TEXT), '')"
	if s.kind == config.DBSQLite {
		selectExpires = "COALESCE(expires_at, '')"
		selectAccepted = "COALESCE(accepted_at, '')"
	}
	q := "SELECT id, email, role, token, " + selectExpires + ", " + selectAccepted + ", " +
		"COALESCE(created_by_id, 0) FROM invites WHERE token = " + s.ph(1)
	var (
		inv         Invite
		expiresStr  string
		acceptedStr string
	)
	err := s.db.QueryRowContext(ctx, q, tokenHash).Scan(
		&inv.ID, &inv.Email, &inv.Role, &inv.TokenHash,
		&expiresStr, &acceptedStr, &inv.CreatedByID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Invite{}, ErrInviteNotFound
		}
		return Invite{}, fmt.Errorf("store: get invite: %w", err)
	}
	inv.ExpiresAt = parseInviteTime(expiresStr)
	inv.AcceptedAt = parseInviteTime(acceptedStr)
	if inv.AcceptedAt > 0 {
		return Invite{}, ErrInviteNotFound
	}
	if inv.ExpiresAt > 0 && time.Now().UnixMilli() > inv.ExpiresAt {
		return Invite{}, ErrInviteNotFound
	}
	return inv, nil
}

// MarkInviteAccepted помечает приглашение принятым.
func (s *DBStore) MarkInviteAccepted(ctx context.Context, id string) error {
	var q string
	var args []any
	if s.kind == config.DBSQLite {
		q = "UPDATE invites SET accepted_at = " + s.ph(1) + " WHERE id = " + s.ph(2)
		args = []any{time.Now().UTC().Format("2006-01-02T15:04:05Z"), id}
	} else {
		q = "UPDATE invites SET accepted_at = now() WHERE id = " + s.ph(1)
		args = []any{id}
	}
	if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
		return fmt.Errorf("store: mark invite accepted: %w", err)
	}
	return nil
}

// DeleteInvitesByEmail удаляет непринятые приглашения для адреса
// (новое приглашение отменяет прежние).
func (s *DBStore) DeleteInvitesByEmail(ctx context.Context, email string) error {
	q := "DELETE FROM invites WHERE LOWER(email) = LOWER(" + s.ph(1) + ") AND accepted_at IS NULL"
	if _, err := s.db.ExecContext(ctx, q, email); err != nil {
		return fmt.Errorf("store: delete invites: %w", err)
	}
	return nil
}

// parseInviteTime разбирает время из text/timestamp в unix ms (0 — пусто).
// PG отдаёт «2006-01-02 15:04:05.999999+00» (через CAST AS TEXT — «2006-01-02
// 15:04:05+00» либо с зоной), SQLite — ISO-8601 c «Z».
func parseInviteTime(sv string) int64 {
	sv = strings.TrimSpace(sv)
	if sv == "" {
		return 0
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999-07",
		"2006-01-02 15:04:05-07",
		"2006-01-02 15:04:05.999999-07:00",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05.999999",
		"2006-01-02 15:04:05",
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, sv); err == nil {
			return t.UTC().UnixMilli()
		}
	}
	return 0
}
