package migrate

import (
	"context"
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

type nopLogger struct{}

func (nopLogger) Infof(string, string, ...any)  {}
func (nopLogger) Debugf(string, string, ...any) {}

func TestUpgradeGenreCatalogue(t *testing.T) {
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	migrations, err := loadMigrations(DialectSQLite)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := applyMigrations(ctx, db, DialectSQLite, migrations[:7], nil); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO catalogs (id, name, path) VALUES (1, 'root', '.');
		INSERT INTO books (id, catalog_id, filename, path) VALUES (1, 1, 'a', '.'), (2, 1, 'b', '.'), (3, 1, 'c', '.');
		INSERT INTO genres (id, code) VALUES (1, 'sf_cyberpunk'), (2, ' SF_CYBER_PUNK '), (3, 'unknown code'), (4, 'ЮМОР');
		INSERT INTO book_genres (book_id, genre_id) VALUES (1, 1), (1, 2), (1, 4), (2, 3);`); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(ctx, db, DialectSQLite, nil); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]int{
		`SELECT count(*) FROM book_genres WHERE book_id = 1`:                                                                        2,
		`SELECT count(*) FROM book_genres WHERE book_id = 1 AND genre_id = 1`:                                                       1,
		`SELECT count(*) FROM genre_aliases WHERE code = 'sf_cyber_punk' AND genre_id = 1`:                                          1,
		`SELECT count(*) FROM book_genres bg JOIN genres g ON g.id = bg.genre_id WHERE g.code = 'unknown' AND bg.book_id IN (2, 3)`: 2,
		`SELECT count(*) FROM legacy_book_genres WHERE book_id = 2 AND code = 'unknown code'`:                                       1,
	} {
		var got int
		if err := db.QueryRowContext(ctx, query).Scan(&got); err != nil || got != want {
			t.Fatalf("%s returned %d, want %d: %v", query, got, want, err)
		}
	}
}

// TestApplySQLite проверяет, что baseline-миграции создают схему на SQLite,
// повторный Apply идемпотентен, а ключевые таблицы существуют.
func TestApplySQLite(t *testing.T) {
	db, err := sql.Open("sqlite", "file::memory:?cache=shared")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	// Один коннект, иначе in-memory БД «теряется» между соединениями.
	db.SetMaxOpenConns(1)

	ctx := context.Background()

	n, err := Apply(ctx, db, DialectSQLite, nopLogger{})
	if err != nil {
		t.Fatalf("apply #1: %v", err)
	}
	if n == 0 {
		t.Fatalf("apply #1: expected migrations to be applied, got 0")
	}

	// Повторный запуск — без изменений.
	n2, err := Apply(ctx, db, DialectSQLite, nopLogger{})
	if err != nil {
		t.Fatalf("apply #2: %v", err)
	}
	if n2 != 0 {
		t.Fatalf("apply #2: expected 0 applied, got %d", n2)
	}

	// Проверяем наличие таблиц.
	for _, tbl := range []string{
		"app_meta", "schema_migrations", "counters", "scan_runs",
		"catalogs", "books", "authors", "book_authors", "genres",
		"book_genres", "series", "book_series", "users", "invites",
		"sessions", "bookshelf", "bookmarks", "annotations_cache",
		"book_covers", "downloads", "registration_requests", "audit_log", "settings",
		"scan_files", "system_events", "book_ratings", "book_comments",
		"mail_smtp", "mail_sent", "email_tokens",
		// Миграция 11: личные сообщения и подписки.
		"dm_conversations", "dm_participants", "dm_messages",
		"dm_notifications", "user_subscriptions",
		// Миграция 2: брендирование сайта.
		"branding",
		// Миграция 7: привязки Telegram.
		"telegram_accounts", "genre_groups", "genre_aliases", "legacy_book_genres", "whatsapp_accounts", "whatsapp_addresses",
	} {
		ok, err := tableExists(ctx, db, DialectSQLite, tbl)
		if err != nil {
			t.Fatalf("tableExists %s: %v", tbl, err)
		}
		if !ok {
			t.Errorf("table %q not created", tbl)
		}
	}

	// Версия схемы.
	v, err := CurrentVersion(ctx, db, DialectSQLite)
	if err != nil {
		t.Fatalf("current version: %v", err)
	}
	if v != 11 {
		t.Errorf("schema_version = %d, want 11", v)
	}

	// Колонка подтверждения адреса появилась в миграции 9.
	if _, err := db.ExecContext(ctx,
		`INSERT INTO users (username, email) VALUES ('colcheck', 'c@example.com')`); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	var verified any
	if err := db.QueryRowContext(ctx,
		`SELECT email_verified_at FROM users WHERE username = 'colcheck'`).Scan(&verified); err != nil {
		t.Errorf("users.email_verified_at: %v", err)
	}

	// Колонки миграций 4-6: признак ограниченного доступа (restricted),
	// переводчик (translator) и флаг «аннотация вычитана из файла»
	// (annotation_loaded). У новой строки первые две должны быть пустыми
	// значениями по умолчанию, флаг - NULL («файл ещё не читали»).
	if _, err := db.ExecContext(ctx,
		`INSERT INTO catalogs (id, name, path) VALUES (1, 'root', '/c')`); err != nil {
		t.Fatalf("insert catalog: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO books (id, catalog_id, filename, path, title) VALUES (1, 1, 'a.fb2', '/c/a.fb2', 'A')`); err != nil {
		t.Fatalf("insert book: %v", err)
	}
	var restricted any
	var translator, annotationLoaded any
	if err := db.QueryRowContext(ctx,
		`SELECT restricted, translator, annotation_loaded FROM books WHERE id = 1`).
		Scan(&restricted, &translator, &annotationLoaded); err != nil {
		t.Fatalf("books: новые колонки недоступны: %v", err)
	}
	if restricted != int64(0) && restricted != "0" {
		t.Errorf("books.restricted по умолчанию = %v, ожидалось 0", restricted)
	}
	if translator != nil || annotationLoaded != nil {
		t.Errorf("translator/annotation_loaded у новой книги должны быть NULL, получено %v/%v",
			translator, annotationLoaded)
	}

	// Ограничение «ровно один root».
	if _, err := db.ExecContext(ctx,
		`INSERT INTO users (username, role, is_root) VALUES ('root1', 'admin', 1)`); err != nil {
		t.Fatalf("insert root1: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO users (username, role, is_root) VALUES ('root2', 'admin', 1)`); err == nil {
		t.Errorf("expected second root to violate unique index")
	}
}
