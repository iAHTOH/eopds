package store

import (
	"context"
	"fmt"
	"strings"
)

// ProfileUpdate — редактируемые пользователем поля профиля.
// Email == nil — не менять; *Email == "" — очистить.
type ProfileUpdate struct {
	UserID       int64
	DisplayName  string
	Email        *string
	PrefLang     string
	PrefTheme    string
	ReadFont     string
	ReadFontSize int
	// ReadVoice — голос серверного синтеза речи ('' — как в настройках сервера).
	ReadVoice string
}

// UpdateProfile обновляет имя, email и предпочтения пользователя.
//
// Смена адреса почты сбрасывает отметку подтверждения: новый адрес
// подтверждается заново (см. SetEmailVerified). Если адрес не изменился,
// отметка сохраняется.
func (s *DBStore) UpdateProfile(ctx context.Context, p ProfileUpdate) error {
	if p.UserID <= 0 {
		return fmt.Errorf("store: update profile: bad user id")
	}
	displayName := strings.TrimSpace(p.DisplayName)

	// Email меняем только если передан (nil → оставить прежний).
	if p.Email == nil {
		q := fmt.Sprintf(
			"UPDATE users SET display_name = %s, pref_lang = %s, pref_theme = %s, "+
				"read_font = %s, read_font_size = %s, read_voice = %s WHERE id = %s",
			s.ph(1), s.ph(2), s.ph(3), s.ph(4), s.ph(5), s.ph(6), s.ph(7))
		_, err := s.db.ExecContext(ctx, q,
			displayName, p.PrefLang, p.PrefTheme, p.ReadFont, p.ReadFontSize, p.ReadVoice, p.UserID)
		if err != nil {
			return fmt.Errorf("store: update profile: %w", err)
		}
		return nil
	}

	var emailArg any
	newEmail := strings.TrimSpace(*p.Email)
	if newEmail != "" {
		emailArg = newEmail
	}
	// Подтверждение сбрасывается только при фактической смене адреса.
	// Сравнение без учёта регистра: адрес почты регистронезависим.
	q := fmt.Sprintf(
		"UPDATE users SET display_name = %s, email = %s, pref_lang = %s, pref_theme = %s, "+
			"read_font = %s, read_font_size = %s, read_voice = %s, "+
			"email_verified_at = CASE WHEN LOWER(COALESCE(email, '')) = LOWER(COALESCE(%s, '')) "+
			"THEN email_verified_at ELSE NULL END "+
			"WHERE id = %s",
		s.ph(1), s.ph(2), s.ph(3), s.ph(4), s.ph(5), s.ph(6), s.ph(7), s.ph(8), s.ph(9))
	_, err := s.db.ExecContext(ctx, q,
		displayName, emailArg, p.PrefLang, p.PrefTheme, p.ReadFont, p.ReadFontSize, p.ReadVoice,
		emailArg, p.UserID)
	if err != nil {
		return fmt.Errorf("store: update profile: %w", err)
	}
	return nil
}

func (s *DBStore) SetOPDSFormat(ctx context.Context, id int64, format string) error {
	q := "UPDATE users SET opds_format = " + s.ph(1) + " WHERE id = " + s.ph(2)
	if _, err := s.db.ExecContext(ctx, q, format, id); err != nil {
		return fmt.Errorf("store: set OPDS format: %w", err)
	}
	return nil
}

// SetEmailVerified returns true only for the transition to verified.
func (s *DBStore) SetEmailVerified(ctx context.Context, id int64, email string, ts int64) (bool, error) {
	q := fmt.Sprintf("UPDATE users SET email_verified_at = %s "+
		"WHERE id = %s AND is_active AND LOWER(COALESCE(email, '')) = LOWER(%s) "+
		"AND COALESCE(email_verified_at, 0) = 0",
		s.ph(1), s.ph(2), s.ph(3))
	result, err := s.db.ExecContext(ctx, q, ts, id, strings.TrimSpace(email))
	if err != nil {
		return false, fmt.Errorf("store: set email verified: %w", err)
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// ClearEmailVerified сбрасывает отметку подтверждения (адрес изменён).
func (s *DBStore) ClearEmailVerified(ctx context.Context, id int64) error {
	q := fmt.Sprintf("UPDATE users SET email_verified_at = NULL WHERE id = %s", s.ph(1))
	if _, err := s.db.ExecContext(ctx, q, id); err != nil {
		return fmt.Errorf("store: clear email verified: %w", err)
	}
	return nil
}

// SetUserAvatar устанавливает имя файла аватара (” — удалить).
func (s *DBStore) SetUserAvatar(ctx context.Context, id int64, avatar string) error {
	var arg any
	if a := strings.TrimSpace(avatar); a != "" {
		arg = a
	}
	q := fmt.Sprintf("UPDATE users SET avatar = %s WHERE id = %s", s.ph(1), s.ph(2))
	if _, err := s.db.ExecContext(ctx, q, arg, id); err != nil {
		return fmt.Errorf("store: set avatar: %w", err)
	}
	return nil
}

func (s *DBStore) DeleteUserSessionsExcept(ctx context.Context, userID int64, keepID string) (int64, error) {
	q := fmt.Sprintf("DELETE FROM sessions WHERE user_id = %s", s.ph(1))
	args := []any{userID}
	if keepID != "" {
		q += fmt.Sprintf(" AND id <> %s", s.ph(2))
		args = append(args, keepID)
	}
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return 0, fmt.Errorf("store: delete user sessions: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}
