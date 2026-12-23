// Package migrate применяет встроенные миграции PostgreSQL и SQLite по одной транзакции на версию.
// Пакет store блокирует одновременные миграции из нескольких процессов.
package migrate

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
)

//go:embed migrations/pg/*.sql migrations/sqlite/*.sql
var migrationsFS embed.FS

type Dialect string

const (
	DialectPostgres Dialect = "pg"
	DialectSQLite   Dialect = "sqlite"
)

// Logger — минимальный интерфейс логирования (совместим с logx.Logger).
type Logger interface {
	Infof(module, format string, args ...any)
	Debugf(module, format string, args ...any)
}

type migration struct {
	version int
	name    string
	sql     string
}

// loadMigrations читает встроенные миграции для указанного диалекта.
func loadMigrations(d Dialect) ([]migration, error) {
	if d != DialectPostgres && d != DialectSQLite {
		return nil, fmt.Errorf("migrate: unsupported dialect %q", d)
	}
	files, err := fs.Glob(migrationsFS, "migrations/"+string(d)+"/*.sql")
	if err != nil {
		return nil, err
	}

	var out []migration
	seen := make(map[int]string)
	for _, file := range files {
		name := path.Base(file)
		// Имя файла: NNNN_description.sql
		base := strings.TrimSuffix(name, ".sql")
		underscore := strings.IndexByte(base, '_')
		if underscore <= 0 {
			return nil, fmt.Errorf("migrate: bad migration filename %q (want NNNN_desc.sql)", name)
		}
		version, err := strconv.Atoi(base[:underscore])
		if err != nil || version <= 0 {
			return nil, fmt.Errorf("migrate: bad version in %q: %v", name, err)
		}
		if prev, ok := seen[version]; ok {
			return nil, fmt.Errorf("migrate: duplicate version %d in %q and %q", version, prev, name)
		}
		seen[version] = name

		b, err := migrationsFS.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("migrate: read %s: %w", file, err)
		}
		out = append(out, migration{version: version, name: name, sql: string(b)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	return out, nil
}

// tableExists проверяет наличие таблицы (диалект-специфично).
func tableExists(ctx context.Context, db *sql.DB, d Dialect, name string) (bool, error) {
	var q string
	switch d {
	case DialectPostgres:
		q = `SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = 'public' AND table_name = $1)`
	case DialectSQLite:
		q = `SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?)`
	default:
		return false, fmt.Errorf("migrate: unsupported dialect %q", d)
	}
	var ok bool
	if err := db.QueryRowContext(ctx, q, name).Scan(&ok); err != nil {
		return false, err
	}
	return ok, nil
}

// appliedMigrations читает журнал применённых миграций: версия → описание
// (для встроенных миграций это имя файла).
func appliedMigrations(ctx context.Context, db *sql.DB) (map[int]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT version, COALESCE(description, '') FROM schema_migrations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	applied := make(map[int]string)
	for rows.Next() {
		var v int
		var name string
		if err := rows.Scan(&v, &name); err != nil {
			return nil, err
		}
		applied[v] = strings.TrimSpace(name)
	}
	return applied, rows.Err()
}

// checkAppliedNames предупреждает, когда запись журнала описывает не ту
// миграцию, что файл с тем же номером. Так бывает после перенумерации:
// например, версия 13 в старом журнале — 0013_read_voice.sql, а в новом
// наборе это baseline. Считать такую версию применённой нельзя: изменения
// файла с этим номером в БД не попали, и молчать об этом не стоит.
func checkAppliedNames(applied map[int]string, migs []migration, log Logger) {
	if log == nil {
		return
	}
	for _, m := range migs {
		have, ok := applied[m.version]
		if !ok || have == "" || have == m.name || strings.Contains(have, "baseline") {
			continue
		}
		msg := fmt.Sprintf("версия %d записана в журнале как %q, ожидается %s: "+
			"миграция с этим номером в БД не применялась", m.version, have, m.name)
		if w, ok := log.(interface {
			Warnf(module, format string, args ...any)
		}); ok {
			w.Warnf("migrate", "%s", msg)
			continue
		}
		log.Infof("migrate", "%s", msg)
	}
}

// recordApplied фиксирует миграцию в schema_migrations.
func recordApplied(ctx context.Context, tx *sql.Tx, d Dialect, version int, name string) error {
	q := `INSERT INTO schema_migrations (version, description) VALUES ($1, $2)`
	if d == DialectSQLite {
		q = `INSERT INTO schema_migrations (version, description) VALUES (?, ?)`
	}
	_, err := tx.ExecContext(ctx, q, version, name)
	return err
}

// Apply применяет все недостающие миграции для диалекта.
// Возвращает число реально применённых миграций.
func Apply(ctx context.Context, db *sql.DB, d Dialect, log Logger) (int, error) {
	migs, err := loadMigrations(d)
	if err != nil {
		return 0, err
	}
	return applyMigrations(ctx, db, d, migs, log)
}

// applyMigrations — ядро применения набора миграций (тестируемое отдельно,
// в т.ч. с синтетическим набором для проверки апгрейда схемы).
func applyMigrations(ctx context.Context, db *sql.DB, d Dialect, migs []migration, log Logger) (int, error) {
	if len(migs) == 0 {
		return 0, fmt.Errorf("migrate: no migrations for dialect %q", d)
	}

	has, err := tableExists(ctx, db, d, "schema_migrations")
	if err != nil {
		return 0, fmt.Errorf("migrate: check schema_migrations: %w", err)
	}

	applied := make(map[int]bool)
	if has {
		names, err := appliedMigrations(ctx, db)
		if err != nil {
			return 0, fmt.Errorf("migrate: read applied versions: %w", err)
		}
		for v := range names {
			applied[v] = true
		}
		checkAppliedNames(names, migs, log)
	}

	// Схлопнутые миграции: если БД остановилась на промежуточной версии, а
	// миграции до неё объединены в baseline, продолжать нельзя — baseline
	// упадёт на существующих таблицах. Сообщаем об этом честно и до запуска.
	if err := checkSquashed(applied, migs); err != nil {
		return 0, err
	}

	count := 0
	for _, m := range migs {
		if applied[m.version] {
			continue
		}

		// Baseline (версия 1) при пустой БД выполняется как есть: он создаёт
		// schema_migrations и сразу пишет в неё запись. Для последующих миграций
		// фиксируем в той же транзакции.
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return count, fmt.Errorf("migrate: begin v%d: %w", m.version, err)
		}

		if _, err := tx.ExecContext(ctx, m.sql); err != nil {
			_ = tx.Rollback()
			return count, fmt.Errorf("migrate: exec v%d (%s): %w", m.version, m.name, err)
		}

		// Baseline-файл (первая миграция на пустой БД) сам вставляет запись в
		// schema_migrations и app_meta; повторная запись вызовет конфликт по PK.
		if has {
			if err := recordApplied(ctx, tx, d, m.version, m.name); err != nil {
				_ = tx.Rollback()
				return count, fmt.Errorf("migrate: record v%d: %w", m.version, err)
			}
		}

		if err := tx.Commit(); err != nil {
			return count, fmt.Errorf("migrate: commit v%d: %w", m.version, err)
		}

		if log != nil {
			log.Infof("migrate", "applied %s", m.name)
		}
		count++
		has = true // после первой миграции schema_migrations существует
	}

	// Версия схемы в app_meta должна совпадать с журналом применённых
	// миграций: baseline пишет её сам, а последующие файлы об этом не
	// заботятся. Расхождение лечим здесь — и для только что применённых
	// миграций, и для установок, где app_meta отстала (например, 0014
	// применилась, а schema_version осталась 13).
	if has {
		if err := syncSchemaVersion(ctx, db, d); err != nil {
			return count, err
		}
	}

	if log != nil {
		if count == 0 {
			log.Infof("migrate", "schema up to date (dialect=%s)", d)
		} else {
			log.Infof("migrate", "schema updated: %d migration(s) (dialect=%s)", count, d)
		}
	}
	return count, nil
}

// syncSchemaVersion выставляет app_meta.schema_version по наибольшей версии
// в schema_migrations. Если таблицы app_meta нет (очень старая БД) — ничего
// не делает.
func syncSchemaVersion(ctx context.Context, db *sql.DB, d Dialect) error {
	ok, err := tableExists(ctx, db, d, "app_meta")
	if err != nil || !ok {
		return err
	}
	var v int
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v); err != nil {
		return fmt.Errorf("migrate: read max version: %w", err)
	}
	if v == 0 {
		return nil
	}
	q := `UPDATE app_meta SET schema_version = $1 WHERE id = 1 AND schema_version < $1`
	args := []any{v}
	if d == DialectSQLite {
		q = `UPDATE app_meta SET schema_version = ? WHERE id = 1 AND schema_version < ?`
		args = []any{v, v}
	}
	if _, err := db.ExecContext(ctx, q, args...); err != nil {
		return fmt.Errorf("migrate: update schema_version to %d: %w", v, err)
	}
	return nil
}

// checkSquashed отказывается применять набор миграций к БД, которая
// остановилась на промежуточной версии: после объединения миграций в
// baseline такой БД нечего применить (версии, которая её догонит, больше нет),
// а baseline на существующих таблицах упадёт.
//
// Случаи без ошибки: пустая БД (applied пуст) и БД, где применена вся
// цепочка, включая текущий baseline (применять нечего).
func checkSquashed(applied map[int]bool, migs []migration) error {
	if len(applied) == 0 {
		return nil
	}
	pending := false
	known := make(map[int]bool, len(migs))
	for _, m := range migs {
		known[m.version] = true
		if !applied[m.version] {
			pending = true
		}
	}
	if !pending {
		return nil
	}
	// Базовая версия набора — первый файл. Если в журнале она уже отмечена,
	// установка стоит на baseline или новее: остатки старых записей
	// (версии 1..baseline-1, схлопнутые в baseline) безвредны, применяются
	// только миграции новее. Ошибка ниже — для установок, которые до
	// baseline не дошли.
	baseline := migs[0].version
	for _, m := range migs {
		if m.version < baseline {
			baseline = m.version
		}
	}
	if applied[baseline] {
		return nil
	}
	// Есть что применять, но в БД отмечены версии, которых в наборе больше
	// нет: значит миграции до них схлопнуты в baseline.
	squashed := 0
	for v := range applied {
		if !known[v] && v > squashed {
			squashed = v
		}
	}
	if squashed == 0 {
		return nil
	}
	return fmt.Errorf("migrate: schema is at version %d, but earlier migrations were squashed into baseline %d; "+
		"update this installation step by step to the version that applied schema %d", squashed, migs[len(migs)-1].version, squashed)
}

// CurrentVersion возвращает текущую версию схемы из app_meta.
// Если app_meta нет — возвращает 0.
func CurrentVersion(ctx context.Context, db *sql.DB, d Dialect) (int, error) {
	has, err := tableExists(ctx, db, d, "app_meta")
	if err != nil {
		return 0, err
	}
	if !has {
		return 0, nil
	}
	var v int
	if err := db.QueryRowContext(ctx, `SELECT schema_version FROM app_meta WHERE id = 1`).Scan(&v); err != nil {
		if err == sql.ErrNoRows {
			return 0, nil
		}
		return 0, err
	}
	return v, nil
}
