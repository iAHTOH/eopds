package store

import (
	"archive/zip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/iAHTOH/eopds/internal/media/fb2"
)

// Cover — обложка книги для отдачи HTTP-клиенту.
type Cover struct {
	Data        []byte
	ContentType string
}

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
	_ = s.LoadBookMetadata(ctx, &book)
	data, ctype, err := s.extractCoverFromFile(book.Path, book.Filename)
	if err != nil {
		return Cover{}, err
	}

	c := Cover{Data: data, ContentType: ctype}
	s.writeCoverCache(id, c)    // best-effort
	s.registerCover(ctx, id, c) // best-effort
	return c, nil
}

// withBookFile открывает файл книги (на диске или элемент ZIP) и передаёт
// поток в fn. Операция read переиспользует открытие: и обложка, и
// переводчик извлекаются из одного и того же файла.
func (s *DBStore) withBookFile(path, filename string, fn func(io.Reader) error) error {
	full := s.diskBookPath(path)

	// Книга внутри ZIP: path оканчивается на .zip (или filename внутри архива).
	if strings.HasSuffix(strings.ToLower(path), ".zip") {
		zr, err := zip.OpenReader(full)
		if err != nil {
			return fmt.Errorf("store: open zip: %w", err)
		}
		defer zr.Close()
		if f := findZipBook(zr.File, filename); f != nil {
			rc, err := f.Open()
			if err != nil {
				return fmt.Errorf("store: zip entry: %w", err)
			}
			defer rc.Close()
			return fn(rc)
		}
		return ErrNotFound
	}

	// Обычный файл: <root>/<path>/<filename>.
	f, err := os.Open(filepath.Join(full, filepath.FromSlash(filename)))
	if err != nil {
		return fmt.Errorf("store: open file: %w", err)
	}
	defer f.Close()
	return fn(f)
}

// LoadBookMetadata заполняет только недостающие поля карточки из FB2.
// Пустые результаты помечаются прочитанными, а при ошибке чтения можно повторить попытку.
func (s *DBStore) LoadBookMetadata(ctx context.Context, book *LibraryBook) error {
	if !strings.EqualFold(book.Format, "fb2") ||
		(book.TranslatorLoaded && (book.AnnotationLoaded || book.Annotation != "")) {
		return nil
	}

	var translator, annotation string
	if err := s.withBookFile(book.Path, book.Filename, func(r io.Reader) error {
		meta, err := fb2.Parse(r)
		if err == nil {
			translator, annotation = meta.Translator, meta.Annotation
		}
		return err
	}); err != nil {
		return err
	}

	// Проверяем поля в самой БД: параллельный запрос или скан могли заполнить
	// их, пока открывали архив. Аннотация из БД сохраняется даже без флага.
	const annotationMissing = "annotation = '' AND COALESCE(annotation_loaded, 0) = 0"
	query := "UPDATE books SET translator = COALESCE(translator, " + s.ph(1) + "), " +
		"annotation = CASE WHEN " + annotationMissing + " THEN " + s.ph(2) + " ELSE annotation END, " +
		"annotation_loaded = CASE WHEN " + annotationMissing + " THEN 1 ELSE annotation_loaded END " +
		"WHERE id = " + s.ph(3) + " RETURNING translator, annotation, annotation_loaded"
	var annotationLoaded sql.NullInt64
	if err := s.db.QueryRowContext(ctx, query, strings.TrimSpace(translator),
		strings.TrimSpace(annotation), book.ID).Scan(&translator, &annotation, &annotationLoaded); err != nil {
		return fmt.Errorf("store: save book metadata: %w", err)
	}
	book.Translator = translator
	book.TranslatorLoaded = true
	book.Annotation = annotation
	book.AnnotationLoaded = annotationLoaded.Valid && annotationLoaded.Int64 != 0
	return nil
}

// extractCoverFromFile открывает книгу (файл или элемент ZIP) и извлекает обложку.
func (s *DBStore) extractCoverFromFile(path, filename string) ([]byte, string, error) {
	var data []byte
	var ctype string
	err := s.withBookFile(path, filename, func(r io.Reader) error {
		var derr error
		data, ctype, derr = decodeCover(r)
		return derr
	})
	if err != nil {
		return nil, "", err
	}
	return data, ctype, nil
}

// decodeCover извлекает обложку из потока FB2.
func decodeCover(r io.Reader) ([]byte, string, error) {
	c, err := fb2.ExtractCover(r)
	if err != nil {
		return nil, "", err
	}
	return c.Data, c.ContentType, nil
}

// coverExtByType возвращает расширение по Content-Type.
func coverExtByType(ct string) string {
	switch strings.ToLower(ct) {
	case "image/png":
		return "png"
	case "image/gif":
		return "gif"
	case "image/webp":
		return "webp"
	default:
		return "jpg"
	}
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
	p := filepath.Join(s.cacheDir, fmt.Sprintf("%d.%s", id, coverExtByType(c.ContentType)))
	_ = os.WriteFile(p, c.Data, 0o644)
}

// registerCover записывает факт наличия обложки в book_covers (best-effort).
func (s *DBStore) registerCover(ctx context.Context, id int64, c Cover) {
	q := "INSERT INTO book_covers (book_id, kind, source, format, size_bytes, file_path) " +
		"VALUES (" + s.ph(1) + ", 2, 'extracted', " + s.ph(2) + ", " + s.ph(3) + ", " + s.ph(4) + ")"
	_, _ = s.db.ExecContext(ctx, q, id, coverExtByType(c.ContentType), len(c.Data), "")
}
