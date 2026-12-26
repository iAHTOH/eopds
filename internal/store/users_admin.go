package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Методы управления пользователями (админка /settings?sec=users).
//
// Права проверяются на уровне HTTP-обработчика (см. canManageUser); здесь —
// только операции над БД. Инварианты (не трогать root) дублируются защитно.

// ErrCannotModifyRoot — попытка изменить/удалить root-администратора.
var ErrCannotModifyRoot = errors.New("store: cannot modify root admin")

// CreateManagedUser создаёт пользователя, заведённого админом/модератором.
//
// Отличается от CreateUser тем, что выставляет mustChangePassword (пароль
// задан не самим пользователем). Если role пуста — reader.
func (s *DBStore) CreateManagedUser(ctx context.Context, username, email, passwordHash, role string, mustChange bool) (int64, error) {
	if !mustChange {
		return s.CreateUser(ctx, username, email, passwordHash, role)
	}
	// Своя вставка, чтобы задать must_change_password.
	username = strings.TrimSpace(username)
	if username == "" {
		return 0, errors.New("store: empty username")
	}
	if passwordHash == "" {
		return 0, errors.New("store: empty password hash")
	}
	if role == "" {
		role = "reader"
	}
	var emailArg any
	if e := strings.TrimSpace(email); e != "" {
		emailArg = e
	}
	q := fmt.Sprintf("INSERT INTO users (username, email, password_hash, role, is_root, is_active, must_change_password) "+
		"VALUES (%s, %s, %s, %s, %s, %s, %s) RETURNING id",
		s.ph(1), s.ph(2), s.ph(3), s.ph(4), s.boolFalse(), s.boolTrue(), s.boolTrue())
	var id int64
	if err := s.db.QueryRowContext(ctx, q, username, emailArg, passwordHash, role).Scan(&id); err != nil {
		if isUniqueViolation(err) {
			return 0, ErrRootExists
		}
		return 0, fmt.Errorf("store: create managed user: %w", err)
	}
	return id, nil
}

// SetUserRole меняет роль пользователя. Root менять нельзя.
func (s *DBStore) SetUserRole(ctx context.Context, id int64, role string) error {
	switch role {
	case "admin", "moderator", "reader":
	default:
		return fmt.Errorf("store: invalid role %q", role)
	}
	q := fmt.Sprintf("UPDATE users SET role = %s WHERE id = %s AND is_root = %s",
		s.ph(1), s.ph(2), s.boolFalse())
	res, err := s.db.ExecContext(ctx, q, role, id)
	if err != nil {
		return fmt.Errorf("store: set user role: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// Либо пользователя нет, либо это root (защищён условием is_root = false).
		return ErrCannotModifyRoot
	}
	return nil
}

// SetUserActive включает/выключает пользователя. Root отключить нельзя.
func (s *DBStore) SetUserActive(ctx context.Context, id int64, active bool) error {
	q := fmt.Sprintf("UPDATE users SET is_active = %s WHERE id = %s AND is_root = %s",
		s.ph(1), s.ph(2), s.boolFalse())
	val := s.boolFalse()
	if active {
		val = s.boolTrue()
	}
	res, err := s.db.ExecContext(ctx, q, val, id)
	if err != nil {
		return fmt.Errorf("store: set user active: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrCannotModifyRoot
	}
	return nil
}

// SetUserPasswordManaged задаёт новый хеш пароля и (опционально) флаг
// must_change_password. Root менять нельзя. Опционально отзывает все сессии
// пользователя (keepSession — id сессии, которую сохранить; обычно пусто).
func (s *DBStore) SetUserPasswordManaged(ctx context.Context, id int64, passwordHash string, mustChange bool, keepSession string) error {
	if passwordHash == "" {
		return errors.New("store: empty password hash")
	}
	mc := s.boolFalse()
	if mustChange {
		mc = s.boolTrue()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: set managed password: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	q := fmt.Sprintf("UPDATE users SET password_hash = %s, must_change_password = %s WHERE id = %s AND is_root = %s",
		s.ph(1), s.ph(2), s.ph(3), s.boolFalse())
	res, err := tx.ExecContext(ctx, q, passwordHash, mc, id)
	if err != nil {
		return fmt.Errorf("store: set managed password: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrCannotModifyRoot
	}
	if _, err := s.deleteUserSessionsExceptTx(ctx, tx, id, keepSession); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: set managed password: commit: %w", err)
	}
	return nil
}

// SetUserPasswordAndRevokeSessions атомарно меняет хеш пароля (и снимает
// must_change_password), отзывая остальные сессии пользователя в той же
// транзакции. Ошибка на любом шаге откатывает и пароль, и сессии.
func (s *DBStore) SetUserPasswordAndRevokeSessions(ctx context.Context, id int64, passwordHash, keepSession string) error {
	if passwordHash == "" {
		return errors.New("store: empty password hash")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: set password: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	q := fmt.Sprintf("UPDATE users SET password_hash = %s, must_change_password = %s WHERE id = %s",
		s.ph(1), s.ph(2), s.ph(3))
	if _, err := tx.ExecContext(ctx, q, passwordHash, s.boolFalse(), id); err != nil {
		return fmt.Errorf("store: set password: %w", err)
	}
	if _, err := s.deleteUserSessionsExceptTx(ctx, tx, id, keepSession); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: set password: commit: %w", err)
	}
	return nil
}

func (s *DBStore) deleteUserSessionsExceptTx(ctx context.Context, tx *sql.Tx, userID int64, keepID string) (int64, error) {
	q := fmt.Sprintf("DELETE FROM sessions WHERE user_id = %s", s.ph(1))
	args := []any{userID}
	if keepID != "" {
		q += fmt.Sprintf(" AND id <> %s", s.ph(2))
		args = append(args, keepID)
	}
	res, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, fmt.Errorf("store: delete user sessions: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// ClearMustChangePassword сбрасывает флаг принудительной смены пароля
// (после успешной смены пользователем).
func (s *DBStore) ClearMustChangePassword(ctx context.Context, id int64) error {
	q := fmt.Sprintf("UPDATE users SET must_change_password = %s WHERE id = %s", s.boolFalse(), s.ph(1))
	if _, err := s.db.ExecContext(ctx, q, id); err != nil {
		return fmt.Errorf("store: clear must_change: %w", err)
	}
	return nil
}

// DeleteUser удаляет пользователя и все его сессии. Root удалить нельзя.
// Связанные данные (полка, оценки, отзывы, ЛС) удаляются по каскаду схемы
// либо остаются как исторические записи; здесь критично убрать сессии и
// саму учётную запись.
func (s *DBStore) DeleteUser(ctx context.Context, id int64) error {
	// Сначала проверяем, что это не root.
	q := fmt.Sprintf("SELECT is_root FROM users WHERE id = %s", s.ph(1))
	var isRoot any
	if err := s.db.QueryRowContext(ctx, q, id).Scan(&isRoot); err != nil {
		return fmt.Errorf("store: delete user lookup: %w", err)
	}
	if asBool(isRoot) {
		return ErrCannotModifyRoot
	}
	if _, err := s.DeleteUserSessionsExcept(ctx, id, ""); err != nil {
		return err
	}
	dq := fmt.Sprintf("DELETE FROM users WHERE id = %s", s.ph(1))
	if _, err := s.db.ExecContext(ctx, dq, id); err != nil {
		return fmt.Errorf("store: delete user: %w", err)
	}
	return nil
}
