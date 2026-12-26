package migrate

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// warnLogger собирает предупреждения движка миграций.
type warnLogger struct{ warns []string }

func (l *warnLogger) Infof(string, string, ...any)  {}
func (l *warnLogger) Debugf(string, string, ...any) {}
func (l *warnLogger) Warnf(_ string, format string, args ...any) {
	l.warns = append(l.warns, fmt.Sprintf(format, args...))
}

// Расхождение нумерации: версия 13 в журнале — старая 0013_read_voice.sql,
// а в наборе это baseline. Движок не применяет версию 13 повторно (иначе
// baseline упал бы на существующих таблицах), но предупреждает о чужой
// записи, а миграция 15 доводит недостающее — возвращает таблицу branding.
func TestApplyRestoresBrandingAfterRenumbering(t *testing.T) {
	db := newMemorySQLite(t)
	ctx := context.Background()

	if _, err := Apply(ctx, db, DialectSQLite, &warnLogger{}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	// Имитируем установку со старым журналом: 13 — read_voice, 14 — content_key,
	// миграции 15 нет, таблицы branding нет (в старом baseline её не было).
	if _, err := db.ExecContext(ctx, `UPDATE schema_migrations SET description = '0013_read_voice.sql' WHERE version = 13;
		DELETE FROM schema_migrations WHERE version >= 15;
		DROP TABLE branding;`); err != nil {
		t.Fatalf("подготовка старого журнала: %v", err)
	}

	log := &warnLogger{}
	n, err := Apply(ctx, db, DialectSQLite, log)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if n != 3 {
		t.Errorf("применено миграций %d, ожидались 3 (0015, 0016 и 0017)", n)
	}
	var warns int
	for _, w := range log.warns {
		if strings.Contains(w, "13") && strings.Contains(w, "0013_read_voice.sql") && strings.Contains(w, "0013_baseline.sql") {
			warns++
		}
	}
	if warns != 1 {
		t.Errorf("ожидалось предупреждение о чужой записи версии 13, получено: %v", log.warns)
	}
	var rows int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM branding WHERE id = 1`).Scan(&rows); err != nil {
		t.Fatalf("чтение branding: %v", err)
	}
	if rows != 1 {
		t.Errorf("строка брендирования не создана: %d", rows)
	}
	if v, err := CurrentVersion(ctx, db, DialectSQLite); err != nil || v != 17 {
		t.Errorf("schema_version = %d (%v), ожидалось 17", v, err)
	}

	// Миграция 16 приводит запись журнала к baseline: следующий запуск
	// обходится без предупреждений о чужой записи версии 13.
	quiet := &warnLogger{}
	if _, err := Apply(ctx, db, DialectSQLite, quiet); err != nil {
		t.Fatalf("повторный apply: %v", err)
	}
	var description string
	if err := db.QueryRowContext(ctx, `SELECT description FROM schema_migrations WHERE version = 13`).Scan(&description); err != nil {
		t.Fatalf("чтение журнала: %v", err)
	}
	if !strings.Contains(description, "baseline") {
		t.Errorf("запись версии 13 не выровнена: %q", description)
	}
	if len(quiet.warns) != 0 {
		t.Errorf("после выравнивания журнала предупреждения: %v", quiet.warns)
	}
}

// Чистая установка: все миграции применяются по порядку, предупреждений о
// чужих записях нет, а 0015 ничего не ломает — branding создан baseline.
func TestApplyFreshHasNoNameWarnings(t *testing.T) {
	db := newMemorySQLite(t)
	log := &warnLogger{}
	if _, err := Apply(context.Background(), db, DialectSQLite, log); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if len(log.warns) != 0 {
		t.Errorf("на чистой установке предупреждения: %v", log.warns)
	}
	var rows int
	if err := db.QueryRowContext(context.Background(), `SELECT count(*) FROM branding`).Scan(&rows); err != nil {
		t.Fatalf("чтение branding: %v", err)
	}
	if rows != 1 {
		t.Errorf("строк брендирования %d, ожидалась 1", rows)
	}
}
