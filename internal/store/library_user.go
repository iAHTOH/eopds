package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// Ключ настройки, под которым хранится id служебного пользователя «library».
const libraryUserSettingKey = "library.user_id"

// libraryUsername — имя служебной учётной записи.
const libraryUsername = "library"

// libraryIDCache — кэш id служебного пользователя в пределах процесса:
// избавляет от лишнего SELECT на каждую импортируемую книгу.
var (
	libraryIDMu    sync.Mutex
	libraryIDValue int64
)

// EnsureLibraryUser возвращает id служебного пользователя «library»,
// создавая его при необходимости.
//
// Служебный пользователь — владелец «оценки библиотеки» в book_ratings
// (рейтинг из INPX). Войти под ним нельзя: пароль пустой, учётка отключена.
// В списках пользователей он скрыт (см. фильтр по LibraryUserID).
//
// Создание идемпотентно: ищем по имени, иначе вставляем строку и
// фиксируем id в settings (key=library.user_id).
func (s *DBStore) EnsureLibraryUser(ctx context.Context) (int64, error) {
	libraryIDMu.Lock()
	cached := libraryIDValue
	libraryIDMu.Unlock()
	if cached > 0 {
		return cached, nil
	}

	// 1. id из настроек (мог быть создан другим процессом/ранее).
	if raw, err := s.GetSetting(ctx, libraryUserSettingKey); err == nil && raw != "" {
		if id, perr := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); perr == nil && id > 0 {
			libraryIDMu.Lock()
			libraryIDValue = id
			libraryIDMu.Unlock()
			return id, nil
		}
	}

	// 2. Ищем по имени.
	var id int64
	q := fmt.Sprintf("SELECT id FROM users WHERE username = %s", s.ph(1))
	err := s.db.QueryRowContext(ctx, q, libraryUsername).Scan(&id)
	if err != nil {
		// 3. Не нашли — создаём отключённую учётку без пароля.
		insQ := fmt.Sprintf(
			"INSERT INTO users (username, email, password_hash, role, is_root, is_active, display_name) "+
				"VALUES (%s, %s, %s, %s, %s, %s, %s) RETURNING id",
			s.ph(1), s.ph(2), s.ph(3), s.ph(4), s.ph(5), s.ph(6), s.ph(7))
		insQ = s.bind(insQ, 7)
		if qerr := s.db.QueryRowContext(ctx, insQ,
			libraryUsername, nil, "", "reader", s.boolFalse(), s.boolFalse(), "Library").Scan(&id); qerr != nil {
			if isUniqueViolation(qerr) {
				// Гонка: кто-то создал параллельно — перечитываем.
				if rerr := s.db.QueryRowContext(ctx, q, libraryUsername).Scan(&id); rerr != nil {
					return 0, fmt.Errorf("store: ensure library user: %w", rerr)
				}
			} else {
				return 0, fmt.Errorf("store: ensure library user: %w", qerr)
			}
		}
	}

	if id <= 0 {
		return 0, fmt.Errorf("store: ensure library user: empty id")
	}
	// Кэшируем и фиксируем в настройках (не критично, если не сохранится).
	_ = s.SetSetting(ctx, libraryUserSettingKey, strconv.FormatInt(id, 10), 0)
	libraryIDMu.Lock()
	libraryIDValue = id
	libraryIDMu.Unlock()
	return id, nil
}

// ResetLibraryUserCache сбрасывает кэш id служебного пользователя
// (используется после очистки библиотеки/удаления пользователей).
func ResetLibraryUserCache() {
	libraryIDMu.Lock()
	libraryIDValue = 0
	libraryIDMu.Unlock()
}

// setLibraryRating сохраняет оценку библиотеки для книги (score 0..10, 0 — нет).
// Пишется от служебного пользователя; строка удаляется при score<=0.
func (s *DBStore) setLibraryRating(ctx context.Context, tx *sql.Tx, libraryID, bookID int64, score int) error {
	if libraryID <= 0 || bookID <= 0 {
		return nil
	}
	if score <= 0 {
		q := fmt.Sprintf("DELETE FROM book_ratings WHERE book_id = %s AND user_id = %s", s.ph(1), s.ph(2))
		q = s.bind(q, 2)
		if _, err := tx.ExecContext(ctx, q, bookID, libraryID); err != nil {
			return fmt.Errorf("store: clear library rating: %w", err)
		}
		return nil
	}
	if score > 10 {
		score = 10
	}
	updated := "CURRENT_TIMESTAMP"
	if s.dialectIsPG() {
		updated = "now()"
	}
	q := fmt.Sprintf(
		"INSERT INTO book_ratings (book_id, user_id, score) VALUES (%s, %s, %s) "+
			"ON CONFLICT (book_id, user_id) DO UPDATE SET score = excluded.score, updated_at = %s",
		s.ph(1), s.ph(2), s.ph(3), s.ph(4))
	q = s.bind(q, 4)
	if _, err := tx.ExecContext(ctx, q, bookID, libraryID, score, updated); err != nil {
		return fmt.Errorf("store: set library rating: %w", err)
	}
	return nil
}
