package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/iAHTOH/eopds/internal/media/fb2"
	"github.com/iAHTOH/eopds/internal/media/metadata"
)

// Cover — обложка книги для отдачи HTTP-клиенту.
type Cover = fb2.Cover

// BookCover возвращает обложку книги по id.
//
// Извлечение ленивое: сначала проверяется файловый кэш (<cacheDir>/<id>.<ext>);
// при промахе обложка извлекается из файла книги (FB2, в т.ч. внутри ZIP) и
// кладётся в кэш + регистрируется в book_covers. Для не-FB2/без обложки
// возвращается ErrNoCover.
func (s *DBStore) BookCover(ctx context.Context, id int64) (Cover, error) {
	// 1) Кэш на диске.
	if c, ok := s.readCoverCache(id); ok {
		return c, nil
	}

	// Запрос обложки из списка книг тоже может первым обратиться к FB2.
	book := LibraryBook{ID: id}
	var translator sql.NullString
	var annLoaded sql.NullInt64
	err := s.db.QueryRowContext(ctx,
		"SELECT path, filename, format, translator, annotation, annotation_loaded FROM books WHERE id="+s.ph(1), id).
		Scan(&book.Path, &book.Filename, &book.Format, &translator, &book.Annotation, &annLoaded)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Cover{}, ErrNotFound
		}
		return Cover{}, err
	}
	if !strings.EqualFold(book.Format, "fb2") {
		return Cover{}, fb2.ErrNoCover
	}
	book.Translator = translator.String
	book.TranslatorLoaded = translator.Valid
	book.AnnotationLoaded = annLoaded.Valid && annLoaded.Int64 != 0
	c, data, err := fb2.ExtractCover(func() (io.ReadCloser, error) {
		src, err := s.openBookSource(book.Path, book.Filename, book.Format)
		return src.Reader, err
	}, needsBookMetadata(&book))
	if data != nil {
		// Сохраняем поля даже если обложки нет или её данные повреждены.
		_ = s.saveBookMetadata(ctx, &book, *data)
	}
	if err != nil {
		return Cover{}, err
	}

	s.writeCoverCache(id, c)    // best-effort
	s.registerCover(ctx, id, c) // best-effort
	return c, nil
}

func needsBookMetadata(book *LibraryBook) bool {
	return !book.TranslatorLoaded || (!book.AnnotationLoaded && book.Annotation == "")
}

// LoadBookMetadata заполняет только недостающие поля карточки из FB2.
// Пустые результаты помечаются прочитанными, а при ошибке чтения можно повторить попытку.
func (s *DBStore) LoadBookMetadata(ctx context.Context, book *LibraryBook) error {
	if !strings.EqualFold(book.Format, "fb2") || !needsBookMetadata(book) {
		return nil
	}

	src, err := s.openBookSource(book.Path, book.Filename, book.Format)
	if err != nil {
		return err
	}
	data, err := fb2.Parse(src.Reader)
	_ = src.Reader.Close()
	if err != nil {
		return err
	}
	return s.saveBookMetadata(ctx, book, data)
}

func (s *DBStore) saveBookMetadata(ctx context.Context, book *LibraryBook, data meta.BookData) error {
	// Проверяем поля в самой БД: параллельный запрос или скан могли заполнить
	// их, пока открывали архив. Аннотация из БД сохраняется даже без флага.
	const annotationMissing = "annotation = '' AND COALESCE(annotation_loaded, 0) = 0"
	query := "UPDATE books SET translator = COALESCE(translator, " + s.ph(1) + "), " +
		"annotation = CASE WHEN " + annotationMissing + " THEN " + s.ph(2) + " ELSE annotation END, " +
		"annotation_loaded = CASE WHEN " + annotationMissing + " THEN 1 ELSE annotation_loaded END " +
		"WHERE id = " + s.ph(3) + " RETURNING translator, annotation, annotation_loaded"
	var translator, annotation string
	var annotationLoaded sql.NullInt64
	if err := s.db.QueryRowContext(ctx, query, strings.TrimSpace(data.Translator),
		strings.TrimSpace(data.Annotation), book.ID).Scan(&translator, &annotation, &annotationLoaded); err != nil {
		return fmt.Errorf("store: save book metadata: %w", err)
	}
	book.Translator = translator
	book.TranslatorLoaded = true
	book.Annotation = annotation
	book.AnnotationLoaded = annotationLoaded.Valid && annotationLoaded.Int64 != 0
	return nil
}

// readCoverCache ищет обложку в файловом кэше (любое из поддерживаемых расширений).
func (s *DBStore) readCoverCache(id int64) (Cover, bool) {
	if s.cacheDir == "" {
		return Cover{}, false
	}
	for _, ext := range []string{"jpg", "png", "gif", "webp"} {
		p := filepath.Join(s.cacheDir, fmt.Sprintf("%d.%s", id, ext))
		data, err := os.ReadFile(p)
		if err != nil || len(data) == 0 {
			continue
		}
		contentType := "image/" + ext
		if ext == "jpg" {
			contentType = "image/jpeg"
		}
		return Cover{Data: data, ContentType: contentType}, true
	}
	return Cover{}, false
}

// writeCoverCache сохраняет обложку в файловый кэш (best-effort).
func (s *DBStore) writeCoverCache(id int64, c Cover) {
	if s.cacheDir == "" || len(c.Data) == 0 {
		return
	}
	if err := os.MkdirAll(s.cacheDir, 0o755); err != nil {
		return
	}
	p := filepath.Join(s.cacheDir, fmt.Sprintf("%d.%s", id, c.Ext()))
	_ = os.WriteFile(p, c.Data, 0o644)
}

// registerCover записывает факт наличия обложки в book_covers (best-effort).
func (s *DBStore) registerCover(ctx context.Context, id int64, c Cover) {
	q := "INSERT INTO book_covers (book_id, kind, source, format, size_bytes, file_path) " +
		"VALUES (" + s.ph(1) + ", 2, 'extracted', " + s.ph(2) + ", " + s.ph(3) + ", " + s.ph(4) + ")"
	_, _ = s.db.ExecContext(ctx, q, id, c.Ext(), len(c.Data), "")
}
