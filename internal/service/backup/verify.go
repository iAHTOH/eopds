package backup

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/iAHTOH/eopds/internal/store"
)

// Issue — замечание проверки копий.
type Issue struct {
	File  string `json:"file"`
	Level string `json:"level"` // error | warn
	Text  string `json:"text"`
}

// Verify проверяет копии в каталоге: читает каждую (расшифровывая паролем),
// разбирает формат и проверяет структуру. Замечания возвращаются списком,
// ошибка — только если сам каталог недоступен.
//
// onProgress вызывается после каждой копии (может быть nil).
func Verify(ctx context.Context, dir, password string, onProgress func(done, total int)) ([]Issue, error) {
	copies, err := List(dir)
	if err != nil {
		return nil, err
	}
	var issues []Issue
	for i, c := range copies {
		if ctx.Err() != nil {
			return issues, ctx.Err()
		}
		if onProgress != nil {
			onProgress(i, len(copies))
		}
		path := filepath.Join(dir, c.Name)
		data, meta, err := Load(path, password)
		switch {
		case errors.Is(err, ErrPasswordNeeded):
			issues = append(issues, Issue{File: c.Name, Level: "warn", Text: "зашифрована: содержимое без пароля не проверить"})
			continue
		case err != nil:
			issues = append(issues, Issue{File: c.Name, Level: "error", Text: err.Error()})
			continue
		}
		if len(data.Tables) == 0 {
			issues = append(issues, Issue{File: c.Name, Level: "error", Text: "в копии нет пользовательских таблиц"})
			continue
		}
		if !hasUsers(data) {
			issues = append(issues, Issue{File: c.Name, Level: "warn", Text: "в копии нет пользователей"})
		}
		if meta.Books != data.BookCount() {
			issues = append(issues, Issue{File: c.Name, Level: "warn", Text: fmt.Sprintf("шапка указывает %d книг, в данных %d", meta.Books, data.BookCount())})
		}
		for _, f := range data.Files {
			if strings.HasPrefix(f.Path, "..") || filepath.IsAbs(f.Path) {
				issues = append(issues, Issue{File: c.Name, Level: "error", Text: "подозрительный путь файла: " + f.Path})
			}
		}
	}
	if onProgress != nil {
		onProgress(len(copies), len(copies))
	}
	return issues, nil
}

// hasUsers проверяет, что в снимке есть пользователи: ради них копия и
// делается. Пустая таблица users означает, что восстанавливать нечего.
func hasUsers(data *store.UserData) bool {
	for i := range data.Tables {
		t := &data.Tables[i]
		if t.Name == "users" && len(t.Rows) > 0 {
			return true
		}
	}
	return false
}
