package store

import (
	"context"
	"fmt"
)

// ClearResult — счётчики удалённых записей после очистки библиотеки.
type ClearResult struct {
	Books    int64
	Authors  int64
	Series   int64
	Genres   int64
	Catalogs int64
}

// ClearLibrary полностью очищает каталог книг: книги и связанные сущности
// (авторы, серии, жанры, каталоги) вместе со связями и производными данными
// (обложки, закладки, кэш аннотаций, скачивания, полка).
//
// НЕ трогает: пользователей, настройки, сессии, счётчики, журнал аудита.
// Всё выполняется в одной транзакции — либо целиком, либо никак.
func (s *DBStore) ClearLibrary(ctx context.Context) (ClearResult, error) {
	return s.ClearLibraryProgress(ctx, nil)
}

// ClearLibraryProgress — как ClearLibrary, но сообщает об этапах через onStage.
// Этапы: prepare, relations, aux, books, refs, catalogs, commit.
// Нужен для плашки прогресса в UI: DELETE по 700k+ книг идёт минутами.
func (s *DBStore) ClearLibraryProgress(ctx context.Context, onStage func(stage string)) (ClearResult, error) {
	stage := func(name string) {
		if onStage != nil {
			onStage(name)
		}
	}

	stage("prepare")
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ClearResult{}, fmt.Errorf("store: clear: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Порядок удаления — от зависимых к базовым (FK ON DELETE не везде CASCADE).
	// Связи и производные данные отделены этапами, чтобы плашка показывала,
	// на чём именно сейчас идёт время.
	stage("relations")
	for _, t := range []string{"book_authors", "book_genres", "book_series"} {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+t); err != nil {
			return ClearResult{}, fmt.Errorf("store: clear %s: %w", t, err)
		}
	}

	stage("aux")
	for _, t := range []string{
		"book_covers",
		"bookmarks",
		"annotations_cache",
		"downloads",
		"bookshelf",
		"scan_files",
	} {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+t); err != nil {
			return ClearResult{}, fmt.Errorf("store: clear %s: %w", t, err)
		}
	}

	var res ClearResult
	stage("books")
	if r, err := tx.ExecContext(ctx, "DELETE FROM books"); err != nil {
		return ClearResult{}, fmt.Errorf("store: clear books: %w", err)
	} else {
		res.Books, _ = r.RowsAffected()
	}

	stage("refs")
	for _, item := range []struct {
		table string
		dst   *int64
	}{
		{"authors", &res.Authors},
		{"series", &res.Series},
		{"genres", &res.Genres},
	} {
		r, err := tx.ExecContext(ctx, "DELETE FROM "+item.table)
		if err != nil {
			return ClearResult{}, fmt.Errorf("store: clear %s: %w", item.table, err)
		}
		n, _ := r.RowsAffected()
		*item.dst = n
	}

	stage("catalogs")
	if r, err := tx.ExecContext(ctx, "DELETE FROM catalogs"); err != nil {
		return ClearResult{}, fmt.Errorf("store: clear catalogs: %w", err)
	} else {
		res.Catalogs, _ = r.RowsAffected()
	}

	stage("commit")
	if err := tx.Commit(); err != nil {
		return ClearResult{}, fmt.Errorf("store: clear: commit: %w", err)
	}
	s.InvalidateRandomBooks()
	// Кэши импорта ссылаются на удалённые id — обязательно сбросить.
	s.ResetIngestCaches()
	return res, nil
}
