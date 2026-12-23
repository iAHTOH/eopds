package migrate

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

type nopLogger struct{}

func (nopLogger) Infof(string, string, ...any)  {}
func (nopLogger) Debugf(string, string, ...any) {}

// Схлопнутые миграции: БД, остановившаяся на промежуточной версии (миграций
// до неё в наборе больше нет), получает честную ошибку до запуска SQL, а не
// падение baseline на существующих таблицах.
func TestApplyRefusesSquashedSchema(t *testing.T) {
	db := newMemorySQLite(t)
	ctx := context.Background()

	// Актуальная схема (baseline 13), затем делаем вид, что БД остановилась
	// на промежуточной версии: записи 13 в журнале нет, зато есть старая 12.
	if _, err := Apply(ctx, db, DialectSQLite, nopLogger{}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version >= 13;
		INSERT OR IGNORE INTO schema_migrations (version, description) VALUES (12, 'library search');`); err != nil {
		t.Fatalf("подготовка промежуточной версии: %v", err)
	}

	n, err := Apply(ctx, db, DialectSQLite, nopLogger{})
	if err == nil {
		t.Fatalf("ожидалась ошибка схлопывания, применилось миграций: %d", n)
	}
	if !strings.Contains(err.Error(), "squashed") {
		t.Fatalf("ошибка не про схлопывание: %v", err)
	}
	if !strings.Contains(err.Error(), "version 12") {
		t.Errorf("в ошибке нет версии остановки: %v", err)
	}
}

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
	migs, err := loadMigrations(DialectSQLite)
	if err != nil {
		t.Fatalf("load migrations: %v", err)
	}
	if want := migs[len(migs)-1].version; v != want {
		t.Errorf("schema_version = %d, want %d", v, want)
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

// Установка, обновлявшаяся поштучными миграциями, хранит в журнале записи
// 1..baseline-1. После схлопывания это не повод отказывать в обновлении:
// baseline уже применён, применять нужно только новые миграции.
func TestCheckSquashedAllowsLegacyEntries(t *testing.T) {
	migs := []migration{{version: 13, name: "0013_baseline"}, {version: 14, name: "0014_content_key"}}
	applied := make(map[int]bool)
	for v := 1; v <= 13; v++ {
		applied[v] = true
	}
	if err := checkSquashed(applied, migs); err != nil {
		t.Fatalf("установка на baseline 13 не должна считаться схлопнутой: %v", err)
	}
	// Установка, не дошедшая до baseline, по-прежнему получает отказ.
	old := make(map[int]bool)
	for v := 1; v <= 12; v++ {
		old[v] = true
	}
	if err := checkSquashed(old, migs); err == nil {
		t.Fatal("установка на версии 12 должна получать ошибку схлопывания")
	}
}

// app_meta.schema_version идёт за журналом применённых миграций: baseline
// пишет её сам, а следующие миграции — нет.
func TestApplySyncsSchemaVersion(t *testing.T) {
	db := newMemorySQLite(t)
	ctx := context.Background()
	migs, err := loadMigrations(DialectSQLite)
	if err != nil {
		t.Fatalf("load migrations: %v", err)
	}
	last := migs[len(migs)-1].version

	if _, err := Apply(ctx, db, DialectSQLite, nopLogger{}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	got, err := CurrentVersion(ctx, db, DialectSQLite)
	if err != nil {
		t.Fatalf("current version: %v", err)
	}
	if got != last {
		t.Fatalf("schema_version = %d, ожидалось %d", got, last)
	}

	// Отставшая app_meta (0014 применена, версия осталась 13) выравнивается
	// следующим запуском без применения миграций.
	if _, err := db.ExecContext(ctx, `UPDATE app_meta SET schema_version = 13 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	n, err := Apply(ctx, db, DialectSQLite, nopLogger{})
	if err != nil {
		t.Fatalf("apply #2: %v", err)
	}
	if n != 0 {
		t.Fatalf("применилось миграций: %d, ожидалось 0", n)
	}
	if got, _ := CurrentVersion(ctx, db, DialectSQLite); got != last {
		t.Fatalf("после выравнивания schema_version = %d, ожидалось %d", got, last)
	}
}
