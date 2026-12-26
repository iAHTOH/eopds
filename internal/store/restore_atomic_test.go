package store

import (
	"context"
	"testing"
)

// Восстановление выполняется одной транзакцией: ошибка в середине не должна
// оставлять базу полуочищенной. Внешние ключи SQLite при этом не отключаются.
func TestRestoreUserDataAtomicWithForeignKeys(t *testing.T) {
	ctx := context.Background()
	s, _ := newUserDataTestStore(t)
	if _, err := s.db.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		t.Fatalf("enable foreign keys: %v", err)
	}
	assertFKOn := func() {
		t.Helper()
		var fk int
		if err := s.db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil {
			t.Fatalf("read foreign_keys: %v", err)
		}
		if fk != 1 {
			t.Fatalf("PRAGMA foreign_keys = %d, ожидалось 1", fk)
		}
	}
	assertFKOn()

	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := ex(s, ctx, q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	exec(`INSERT INTO users (id, username, email, password_hash, role, is_root, is_active) VALUES (7, 'old', 'old@example.com', 'h', 'reader', FALSE, TRUE)`)
	exec(`INSERT INTO sessions (id, user_id, expires_at) VALUES ('sess-old', 7, CURRENT_TIMESTAMP)`)
	exec(`INSERT INTO settings (key, value, updated_by_id) VALUES ('site.title', 'Старое', 7)`)

	snap, err := Store(s).UserDataDump(ctx)
	if err != nil {
		t.Fatalf("dump: %v", err)
	}
	assertFKOn()

	// Снимок с валидными users и заведомо битой таблицей settings:
	// users успевает вставиться, после чего восстановление падает.
	bad := &UserData{
		Format:        UserDataFormat,
		FormatVersion: UserDataFormatVersion,
		Tables: []DataTable{
			{
				Name:    "users",
				Columns: []string{"id", "username", "email", "password_hash", "role", "is_root", "is_active"},
				Rows:    [][]any{{7, "new", "new@example.com", "h", "reader", false, true}},
			},
			{
				Name:    "settings",
				Columns: []string{"key", "value", "no_such_column"},
				Rows:    [][]any{{"x", "y", "z"}},
			},
		},
	}
	if err := Store(s).RestoreUserData(ctx, bad); err == nil {
		t.Fatal("ожидалась ошибка восстановления битого снимка")
	}
	assertFKOn()

	// Прежние данные должны остаться целиком: транзакция откатилась.
	var username, title string
	if err := qr(s, ctx, "SELECT username FROM users WHERE id = 7").Scan(&username); err != nil {
		t.Fatalf("старый пользователь пропал после неудачного restore: %v", err)
	}
	if username != "old" {
		t.Fatalf("username = %q, ожидалось old", username)
	}
	var newCount int
	if err := qr(s, ctx, "SELECT COUNT(*) FROM users WHERE username = 'new'").Scan(&newCount); err != nil || newCount != 0 {
		t.Fatalf("частично восстановленные users остались: %d (%v)", newCount, err)
	}
	if err := qr(s, ctx, "SELECT value FROM settings WHERE key = 'site.title'").Scan(&title); err != nil || title != "Старое" {
		t.Fatalf("настройка после отката: %q (%v)", title, err)
	}
	var sessions int
	if err := qr(s, ctx, "SELECT COUNT(*) FROM sessions WHERE id = 'sess-old'").Scan(&sessions); err != nil || sessions != 1 {
		t.Fatalf("сессия после отката: %d (%v)", sessions, err)
	}

	// Корректное восстановление при включённых FK проходит (порядок удаления
	// зависимых таблиц соблюдён) и оставляет PRAGMA foreign_keys включённым.
	if err := Store(s).RestoreUserData(ctx, snap); err != nil {
		t.Fatalf("восстановление с включёнными FK: %v", err)
	}
	assertFKOn()
	if err := qr(s, ctx, "SELECT username FROM users WHERE id = 7").Scan(&username); err != nil || username != "old" {
		t.Fatalf("пользователь после restore: %q (%v)", username, err)
	}
	if err := qr(s, ctx, "SELECT value FROM settings WHERE key = 'site.title'").Scan(&title); err != nil || title != "Старое" {
		t.Fatalf("настройка после restore: %q (%v)", title, err)
	}

	// FK действительно работают: ссылка на несуществующего пользователя
	// отклоняется.
	if _, err := ex(s, ctx,
		`INSERT INTO sessions (id, user_id, expires_at) VALUES ('sess-bad', 999999, CURRENT_TIMESTAMP)`); err == nil {
		t.Fatal("вставка сессии с несуществующим user_id прошла при включённых FK")
	}
}
