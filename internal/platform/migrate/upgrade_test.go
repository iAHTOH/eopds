package migrate

import (
	"context"
	"database/sql"
	"testing"
)

// newMemorySQLite открывает in-memory SQLite с единственным соединением
// (иначе база «теряется» между соединениями).
func newMemorySQLite(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file::memory:?cache=shared")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// seedDemoData вставляет по одной строке в ключевые таблицы и возвращает
// значения для проверки их сохранности после апгрейда схемы.
func seedDemoData(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := context.Background()
	stmts := []string{
		`INSERT INTO catalogs (id, name, path) VALUES (1, 'root', '/catalog')`,
		`INSERT INTO books (id, catalog_id, filename, path, title) VALUES (1, 1, 'book.fb2', '/catalog/book.fb2', 'Демо-книга')`,
		`INSERT INTO users (id, username, password_hash, role, is_root) VALUES (1, 'alice', 'hash', 'admin', 1)`,
		`INSERT INTO counters (name, value) VALUES ('downloads', 42)`,
		`INSERT INTO settings (key, value) VALUES ('site_title', 'Моя библиотека')`,
	}
	for _, q := range stmts {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
	}
}

// TestUpgradeAddsColumnKeepsData — главный сценарий: живая БД на схеме v1 с
// данными апгрейдится набором, где появилась новая миграция v2 (ALTER TABLE).
// Проверяем: применяется только v2, schema_version растёт, данные целы,
// повторный запуск идемпотентен.
func TestUpgradeAddsColumnKeepsData(t *testing.T) {
	db := newMemorySQLite(t)
	ctx := context.Background()

	// 1. Ставим актуальную схему из встроенного набора (v1).
	if _, err := Apply(ctx, db, DialectSQLite, nopLogger{}); err != nil {
		t.Fatalf("initial apply: %v", err)
	}
	// 2. Наполняем «живыми» данными.
	seedDemoData(t, db)

	// 3. Готовим набор «как будто выпущен v2»: реальные миграции + синтетическая
	//    миграция, добавляющая колонку и инкрементирующая schema_version.
	base, err := loadMigrations(DialectSQLite)
	if err != nil {
		t.Fatalf("load migrations: %v", err)
	}
	lastVer := base[len(base)-1].version
	v2 := migration{
		version: lastVer + 1,
		name:    "test_add_nickname.sql",
		sql: `ALTER TABLE users ADD COLUMN nickname TEXT NOT NULL DEFAULT '';
UPDATE app_meta SET schema_version = ` + itoa(lastVer+1) + ` WHERE id = 1;`,
	}
	upgraded := append(append([]migration{}, base...), v2)

	// 3a. Прогон апгрейда: должна примениться ровно одна миграция (v2).
	n, err := applyMigrations(ctx, db, DialectSQLite, upgraded, nopLogger{})
	if err != nil {
		t.Fatalf("upgrade apply: %v", err)
	}
	if n != 1 {
		t.Fatalf("upgrade применил %d миграций, ожидалось 1 (только v2)", n)
	}

	// 3b. Версия схемы выросла до v2.
	ver, err := CurrentVersion(ctx, db, DialectSQLite)
	if err != nil {
		t.Fatalf("current version: %v", err)
	}
	if ver != lastVer+1 {
		t.Fatalf("schema_version = %d, ожидалось %d", ver, lastVer+1)
	}

	// 3c. Новая колонка существует и доступна.
	if _, err := db.ExecContext(ctx, `UPDATE users SET nickname = 'alice-nick' WHERE id = 1`); err != nil {
		t.Fatalf("новая колонка nickname недоступна: %v", err)
	}

	// 3d. Данные целы.
	assertDataIntact(t, db)

	// 4. Повторный апгрейд ничего не делает (v1/v2 уже применены).
	n2, err := applyMigrations(ctx, db, DialectSQLite, upgraded, nopLogger{})
	if err != nil {
		t.Fatalf("re-apply: %v", err)
	}
	if n2 != 0 {
		t.Fatalf("повторный apply применил %d, ожидалось 0", n2)
	}
	assertDataIntact(t, db)
}

// TestReapplyKeepsData — повторный Apply без новых миграций не трогает данные
// (защита от случайной потери при рестарте контейнера на той же версии).
func TestReapplyKeepsData(t *testing.T) {
	db := newMemorySQLite(t)
	ctx := context.Background()
	if _, err := Apply(ctx, db, DialectSQLite, nopLogger{}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	seedDemoData(t, db)

	n, err := Apply(ctx, db, DialectSQLite, nopLogger{})
	if err != nil {
		t.Fatalf("re-apply: %v", err)
	}
	if n != 0 {
		t.Fatalf("re-apply применил %d, ожидалось 0", n)
	}
	assertDataIntact(t, db)
}

// assertDataIntact проверяет, что демо-данные на месте после миграций.
func assertDataIntact(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := context.Background()
	cases := []struct {
		name string
		q    string
		want string
	}{
		{"user", `SELECT username FROM users WHERE id = 1`, "alice"},
		{"book", `SELECT title FROM books WHERE id = 1`, "Демо-книга"},
		{"counter", `SELECT CAST(value AS TEXT) FROM counters WHERE name = 'downloads'`, "42"},
		{"setting", `SELECT value FROM settings WHERE key = 'site_title'`, "Моя библиотека"},
	}
	for _, c := range cases {
		var got string
		if err := db.QueryRowContext(ctx, c.q).Scan(&got); err != nil {
			t.Fatalf("%s: чтение после миграции: %v", c.name, err)
		}
		if got != c.want {
			t.Errorf("%s: значение %q, ожидалось %q (данные повреждены)", c.name, got, c.want)
		}
	}
}

// itoa — маленький помощник без импорта strconv в тесте.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
