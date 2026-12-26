package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/iAHTOH/eopds/internal/store"
)

// RestoreOptions — параметры восстановления копии.
type RestoreOptions struct {
	Path     string // файл копии
	Dir      string // каталог хранения копий (для страховочной копии)
	FilesDir string // каталог конфигурации: куда вернуть аватары и брендинг
	Password string // пароль копии (если она зашифрована)

	// Страховочная копия: перед сносом базы сохраняется текущее состояние,
	// чтобы ошибка восстановления не осталась без пути назад.
	SafetyCopy bool
	// Version/Instance — для страховочной копии.
	AppVersion string
	Instance   string
	Now        time.Time
}

// RestoreResult — итог восстановления.
type RestoreResult struct {
	Users     int    `json:"users"`
	Books     int    `json:"books"`
	Rows      int    `json:"rows"`
	Files     int    `json:"files"`
	Safety    string `json:"safety,omitempty"` // имя страховочной копии
	CreatedAt string `json:"created_at,omitempty"`
}

// Restore сносит базу eopds и заливает в неё пользовательские данные из
// копии. Книги создаются скелетами: после восстановления нужно запустить
// сканирование библиотеки, чтобы вернуть метаданные (полки и закладки при
// этом остаются привязанными к тем же книгам по ключу содержимого).
//
// onStage вызывается по ходу (может быть nil): safety, wipe, load, files.
func Restore(ctx context.Context, st store.Store, opts RestoreOptions, onStage func(stage string)) (RestoreResult, error) {
	var res RestoreResult
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if opts.Path == "" {
		return res, errors.New("backup: не указан файл копии")
	}
	data, meta, err := Load(opts.Path, opts.Password)
	if err != nil {
		return res, err
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if !hasUsers(data) {
		return res, errors.New("backup: в копии нет пользователей: восстанавливать нечего")
	}
	if err := validateFiles(opts.FilesDir, data.Files); err != nil {
		return res, fmt.Errorf("backup: файлы пользователей: %w", err)
	}

	if opts.SafetyCopy && opts.Dir != "" {
		if onStage != nil {
			onStage("safety")
		}
		now := opts.Now
		if now.IsZero() {
			now = time.Now().UTC()
		}
		safetyOpts := Options{
			Dir:        opts.Dir,
			FilesDir:   opts.FilesDir,
			Password:   opts.Password,
			AppVersion: opts.AppVersion,
			Instance:   opts.Instance,
			Now:        now,
		}
		if r, err := Create(ctx, st, safetyOpts); err == nil {
			res.Safety = r.Name
		} else if !errors.Is(err, os.ErrPermission) {
			return res, fmt.Errorf("backup: страховочная копия: %w", err)
		}
	}

	if err := ctx.Err(); err != nil {
		return res, err
	}
	if onStage != nil {
		onStage("restore")
	}
	if err := st.RestoreUserData(ctx, data); err != nil {
		return res, err
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if onStage != nil {
		onStage("files")
	}
	files, err := writeFiles(opts.FilesDir, data.Files)
	if err != nil {
		return res, fmt.Errorf("backup: файлы пользователей: %w", err)
	}
	res = RestoreResult{
		Users:  countRows(data, "users"),
		Books:  data.BookCount(),
		Rows:   data.RowCount(),
		Files:  files,
		Safety: res.Safety,
	}
	if !meta.CreatedAt.IsZero() {
		res.CreatedAt = meta.CreatedAt.Format(time.RFC3339)
	}
	return res, nil
}

// countRows — число строк таблицы в снимке.
func countRows(data *store.UserData, name string) int {
	for i := range data.Tables {
		if data.Tables[i].Name == name {
			return len(data.Tables[i].Rows)
		}
	}
	return 0
}

// ResolveCopyPath находит файл копии в каталоге по имени (без выхода за
// пределы каталога).
func ResolveCopyPath(dir, name string) (string, error) {
	base := filepath.Base(name)
	if base == "" || base == "." || base != name {
		return "", errors.New("backup: недопустимое имя файла копии")
	}
	return filepath.Join(dir, base), nil
}
