package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/iAHTOH/eopds/internal/media/bookformat"
	"github.com/iAHTOH/eopds/internal/media/fb2"
	"github.com/iAHTOH/eopds/internal/media/metadata"
)

type Cover = fb2.Cover

// Stop decoding an archive entry when the request or prefetch is canceled.
type coverReader struct {
	io.ReadCloser
	ctx context.Context
}

func (r coverReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.ReadCloser.Read(p)
}

// BookCover ищет обложку в файловом кэше, затем извлекает её из исходной книги.
// Извлечённая обложка попадает в кеш и book_covers. Книга без обложки даёт fb2.ErrNoCover.
func (s *DBStore) BookCover(ctx context.Context, id int64) (Cover, error) {
	if c, ok := s.readCoverCache(id); ok {
		return c, nil
	}
	value, err, _ := s.coverWork.Do("cover:"+strconv.FormatInt(id, 10), func() (any, error) {
		return s.loadBookCover(ctx, id)
	})
	if err != nil {
		return Cover{}, err
	}
	return value.(Cover), nil
}

func (s *DBStore) loadBookCover(ctx context.Context, id int64) (Cover, error) {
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
	if !strings.EqualFold(book.Format, "fb2") && !bookformat.HasCover(book.Format) {
		return Cover{}, fb2.ErrNoCover
	}
	book.Translator = translator.String
	book.TranslatorLoaded = translator.Valid
	book.AnnotationLoaded = annLoaded.Valid && annLoaded.Int64 != 0
	var c Cover
	var data *meta.BookData
	if strings.EqualFold(book.Format, "fb2") {
		const coverTimeout = 15 * time.Second
		extractCtx, cancel := context.WithTimeout(ctx, coverTimeout)
		c, data, err = fb2.ExtractCover(func() (io.ReadCloser, error) {
			src, err := s.openBookSource(book.Path, book.Filename, book.Format)
			if err != nil {
				return nil, err
			}
			return coverReader{ReadCloser: src.Reader, ctx: extractCtx}, nil
		}, needsBookMetadata(&book))
		if err == nil && extractCtx.Err() != nil {
			err = extractCtx.Err()
		}
		cancel()
	} else {
		src, openErr := s.openBookSource(book.Path, book.Filename, book.Format)
		if openErr != nil {
			return Cover{}, openErr
		}
		defer src.Reader.Close()
		c, data, err = bookformat.ExtractCover(ctx, book.Format, src.Reader, src.Size, needsBookMetadata(&book))
	}
	if ctx.Err() != nil {
		return Cover{}, ctx.Err()
	}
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
	supported := strings.EqualFold(book.Format, "fb2") || bookformat.HasMetadata(book.Format)
	return supported && (!book.TranslatorLoaded || (!book.AnnotationLoaded && book.Annotation == ""))
}

// LoadBookMetadata заполняет недостающую аннотацию и переводчика из источника.
// Пустые результаты помечаются прочитанными, а при ошибке чтения можно повторить попытку.
func (s *DBStore) LoadBookMetadata(ctx context.Context, book *LibraryBook) error {
	if !needsBookMetadata(book) {
		return nil
	}

	src, err := s.openBookSource(book.Path, book.Filename, book.Format)
	if err != nil {
		return err
	}
	defer src.Reader.Close()
	var data meta.BookData
	if strings.EqualFold(book.Format, "fb2") {
		data, err = fb2.Parse(coverReader{ReadCloser: src.Reader, ctx: ctx})
	} else {
		data, err = bookformat.ReadMetadata(ctx, book.Format, src.Reader, src.Size)
	}
	if err != nil {
		return err
	}
	return s.saveBookMetadata(ctx, book, data)
}

func (s *DBStore) saveBookMetadata(ctx context.Context, book *LibraryBook, data meta.BookData) error {
	if bookformat.HasMetadata(book.Format) {
		return s.enrichDocumentMetadata(ctx, book, data)
	}
	return s.saveAnnotation(ctx, s.db, book, data)
}

func (s *DBStore) saveAnnotation(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, book *LibraryBook, data meta.BookData) error {
	// Проверяем поля в самой БД: параллельный запрос или скан могли заполнить
	// их, пока открывали архив. Аннотация из БД сохраняется даже без флага.
	const annotationMissing = "annotation = '' AND COALESCE(annotation_loaded, 0) = 0"
	query := "UPDATE books SET translator = COALESCE(translator, " + s.ph(1) + "), " +
		"annotation = CASE WHEN " + annotationMissing + " THEN " + s.ph(2) + " ELSE annotation END, " +
		"annotation_loaded = CASE WHEN " + annotationMissing + " THEN 1 ELSE annotation_loaded END " +
		"WHERE id = " + s.ph(3) + " RETURNING translator, annotation, annotation_loaded"
	var translator, annotation string
	var annotationLoaded sql.NullInt64
	if err := db.QueryRowContext(ctx, query, strings.TrimSpace(data.Translator),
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
	s.writeCoverFile(id, c.Ext(), c.Data)
}

func (s *DBStore) writeCoverFile(id int64, ext string, data []byte) {
	if s.cacheDir == "" || len(data) == 0 {
		return
	}
	if err := os.MkdirAll(s.cacheDir, 0o755); err != nil {
		return
	}
	file, err := os.CreateTemp(s.cacheDir, ".cover-*")
	if err != nil {
		return
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	closeErr := file.Close()
	if err == nil && closeErr == nil {
		_ = os.Rename(file.Name(), filepath.Join(s.cacheDir, fmt.Sprintf("%d.%s", id, ext)))
	}
}

// registerCover записывает факт наличия обложки в book_covers (best-effort).
func (s *DBStore) registerCover(ctx context.Context, id int64, c Cover) {
	q := "INSERT INTO book_covers (book_id, kind, source, format, size_bytes, file_path) " +
		"VALUES (" + s.ph(1) + ", 2, 'extracted', " + s.ph(2) + ", " + s.ph(3) + ", " + s.ph(4) + ")"
	_, _ = s.db.ExecContext(ctx, q, id, c.Ext(), len(c.Data), "")
}
