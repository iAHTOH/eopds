package migrate

import (
	"context"
	"strings"
	"testing"
)

// Миграция 0017 в SQLite добавляет mail_sent.created_at и сохраняет уже
// записанные строки журнала со старым набором колонок.
func TestMigration0017SQLiteAddsMailSentCreatedAt(t *testing.T) {
	db := newMemorySQLite(t)
	ctx := context.Background()

	migs, err := loadMigrations(DialectSQLite)
	if err != nil {
		t.Fatalf("load migrations: %v", err)
	}
	var pre []migration
	for _, m := range migs {
		if m.version <= 16 {
			pre = append(pre, m)
		}
	}
	if len(pre) == 0 {
		t.Fatal("нет миграций до 0017")
	}
	if _, err := applyMigrations(ctx, db, DialectSQLite, pre, nopLogger{}); err != nil {
		t.Fatalf("apply pre-0017: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO mail_sent (ts, recipient, subject, status) VALUES (1700000000000, 'a@example.com', 'Тема', 'sent')`); err != nil {
		t.Fatalf("seed mail_sent: %v", err)
	}

	// Применяем только недостающую 0017.
	n, err := Apply(ctx, db, DialectSQLite, nopLogger{})
	if err != nil {
		t.Fatalf("apply 0017: %v", err)
	}
	if n != 1 {
		t.Fatalf("применилось миграций %d, ожидалась 1", n)
	}

	var createdAt string
	if err := db.QueryRowContext(ctx,
		`SELECT created_at FROM mail_sent WHERE recipient = 'a@example.com'`).Scan(&createdAt); err != nil {
		t.Fatalf("чтение миграции mail_sent.created_at: %v", err)
	}
	if createdAt != "2023-11-14T22:13:20Z" {
		t.Errorf("created_at старой строки = %q, ожидалось 2023-11-14T22:13:20Z", createdAt)
	}

	// Новая строка получает непустое значение по умолчанию.
	if _, err := db.ExecContext(ctx,
		`INSERT INTO mail_sent (ts, recipient) VALUES (1, 'b@example.com')`); err != nil {
		t.Fatalf("insert new mail_sent: %v", err)
	}
	if err := db.QueryRowContext(ctx,
		`SELECT created_at FROM mail_sent WHERE recipient = 'b@example.com'`).Scan(&createdAt); err != nil {
		t.Fatalf("чтение created_at новой строки: %v", err)
	}
	if createdAt == "" {
		t.Error("created_at новой строки пуст: DEFAULT не сработал")
	}

	for _, idx := range []string{"mail_sent_ts_idx", "mail_sent_recipient_idx"} {
		var exists int
		if err := db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, idx).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if exists != 1 {
			t.Errorf("индекс %s отсутствует после пересборки mail_sent", idx)
		}
	}
}

// Парная миграция: PG получает series_search_title_idx и расширяет ссылки
// на bigint-идентификаторы, SQLite — created_at в mail_sent.
func TestMigration0017PairedSchemaAlignment(t *testing.T) {
	pgMigs, err := loadMigrations(DialectPostgres)
	if err != nil {
		t.Fatalf("load pg migrations: %v", err)
	}
	sqMigs, err := loadMigrations(DialectSQLite)
	if err != nil {
		t.Fatalf("load sqlite migrations: %v", err)
	}
	if pgMigs[len(pgMigs)-1].version != sqMigs[len(sqMigs)-1].version {
		t.Fatalf("последние версии не совпадают: pg=%d sqlite=%d",
			pgMigs[len(pgMigs)-1].version, sqMigs[len(sqMigs)-1].version)
	}
	pg := pgMigs[len(pgMigs)-1]
	sq := sqMigs[len(sqMigs)-1]
	if pg.version != 17 || sq.version != 17 {
		t.Fatalf("ожидалась версия 17, получено pg=%d sqlite=%d", pg.version, sq.version)
	}

	normalize := func(s string) string {
		return strings.ToLower(strings.Join(strings.Fields(s), " "))
	}
	pgSQL := normalize(pg.sql)
	for _, want := range []string{
		"create index if not exists series_search_title_idx on public.series (search_title)",
		"alter table public.dm_messages alter column conversation_id type bigint",
		"alter column sender_id type bigint",
		"alter table public.dm_notifications alter column user_id type bigint",
		"alter table public.dm_participants alter column conversation_id type bigint",
		"alter table public.user_subscriptions alter column user_id type bigint",
	} {
		if !strings.Contains(pgSQL, want) {
			t.Errorf("в pg/0017 нет %q", want)
		}
	}
	sqSQL := normalize(sq.sql)
	for _, want := range []string{
		"created_at text not null default (strftime('%y-%m-%dt%h:%m:%sz','now'))",
		"rename to mail_sent",
	} {
		if !strings.Contains(sqSQL, want) {
			t.Errorf("в sqlite/0017 нет %q", want)
		}
	}
}
