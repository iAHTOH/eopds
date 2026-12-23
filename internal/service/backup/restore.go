package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/alexmullins/zip"

	"github.com/iAHTOH/eopds/internal/store"
)

// restoredDir — каталог библиотеки, куда кладутся восстановленные файлы.
// Плоский (имя файла = ключ содержимого), чтобы ничего не перезаписать.
const restoredDir = "restored"

// RestoreOptions — параметры восстановления из резервной копии.
type RestoreOptions struct {
	Dir          string // каталог хранения копий
	Password     string // пароль архива
	Root         string // каталог библиотеки ('' — корень из настроек)
	MetadataOnly bool   // восстановить только записи каталога, без файлов
}

// RestoreResult — итог восстановления.
type RestoreResult struct {
	Restored int      `json:"restored"` // книг восстановлено с файлами
	Metadata int      `json:"metadata"` // восстановлено только метаданных
	Skipped  int      `json:"skipped"`  // уже есть в библиотеке
	Failures []string `json:"failures,omitempty"`
}

// Restore восстанавливает книги из томов резервной копии в библиотеку.
// Книга, ключ содержимого которой уже есть в библиотеке, пропускается:
// восстановление дописывает недостающее, а не перезаписывает библиотеку.
func Restore(ctx context.Context, st store.Store, opts RestoreOptions, onProgress func(done, total int)) (RestoreResult, error) {
	var res RestoreResult
	if opts.Dir == "" {
		return res, fmt.Errorf("backup: не задан каталог хранения")
	}
	if opts.Root == "" {
		opts.Root = st.LibraryRoot()
	}
	volumes, err := ListVolumes(opts.Dir)
	if err != nil {
		return res, err
	}
	owners, err := st.ContentKeyOwners(ctx)
	if err != nil {
		return res, err
	}
	if onProgress != nil {
		onProgress(0, len(volumes))
	}
	for i, v := range volumes {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		zipPath := filepath.Join(opts.Dir, v.Archive)
		passport, err := readPassport(zipPath, opts.Password)
		if err != nil {
			return res, fmt.Errorf("backup: паспорт тома %s: %s", v.Archive, describeReadError(err))
		}
		if err := restoreVolume(ctx, st, opts, zipPath, passport, owners, &res); err != nil {
			return res, err
		}
		if onProgress != nil {
			onProgress(i+1, len(volumes))
		}
	}
	return res, nil
}

// restoreVolume восстанавливает книги одного тома.
func restoreVolume(ctx context.Context, st store.Store, opts RestoreOptions, zipPath string,
	passport Passport, owners map[string]int64, res *RestoreResult) error {
	// Что распаковывать: только книги, которых нет в библиотеке.
	todo := make(map[string]PassportBook)
	for _, b := range passport.Books {
		if b.ContentKey == "" {
			res.Failures = append(res.Failures, b.File+": нет ключа содержимого")
			continue
		}
		if _, ok := owners[b.ContentKey]; ok {
			res.Skipped++
			continue
		}
		if opts.MetadataOnly {
			if err := importRestoredBook(ctx, st, b, "", 0); err != nil {
				res.Failures = append(res.Failures, b.ContentKey+": "+err.Error())
				continue
			}
			owners[b.ContentKey] = -1
			res.Metadata++
			continue
		}
		todo[b.File] = b
	}
	if len(todo) == 0 {
		return nil
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("backup: архив %s: %s", filepath.Base(zipPath), describeReadError(err))
	}
	defer zr.Close()

	dir := filepath.Join(opts.Root, restoredDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("backup: каталог восстановления: %w", err)
	}
	// Паспортный порядок книг сохраняем: файлы в томе идут в том же порядке,
	// но ориентируемся на паспорт, а не на архив.
	for _, b := range passport.Books {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, ok := todo[b.File]; !ok {
			continue
		}
		entry := findArchiveFile(zr, b.File)
		if entry == nil {
			res.Failures = append(res.Failures, b.ContentKey+": файла нет в архиве")
			continue
		}
		if entry.IsEncrypted() {
			if opts.Password == "" {
				return ErrPasswordNeeded
			}
			entry.SetPassword(opts.Password)
		}
		rc, err := entry.Open()
		if err != nil {
			res.Failures = append(res.Failures, b.ContentKey+": "+describeReadError(err))
			continue
		}
		name := b.ContentKey + bookExtFromName(b.File)
		full := filepath.Join(dir, name)
		n, sum, err := extractVerified(rc, full, b)
		_ = rc.Close()
		if err != nil {
			_ = os.Remove(full)
			res.Failures = append(res.Failures, b.ContentKey+": "+err.Error())
			continue
		}
		if err := importRestoredBook(ctx, st, b, restoredDir, n); err != nil {
			_ = os.Remove(full)
			res.Failures = append(res.Failures, b.ContentKey+": "+err.Error())
			continue
		}
		_ = sum
		owners[b.ContentKey] = -1
		res.Restored++
	}
	return nil
}

// extractVerified распаковывает книгу в файл, сверяя размер и SHA-256
// с паспортом: битый архив в библиотеку не попадёт.
func extractVerified(rc io.Reader, full string, b PassportBook) (int64, string, error) {
	f, err := os.OpenFile(full, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, sum), rc)
	if err != nil {
		return 0, "", fmt.Errorf("распаковка: %w", err)
	}
	if err := f.Sync(); err != nil {
		return 0, "", err
	}
	if b.Size > 0 && n != b.Size {
		return 0, "", fmt.Errorf("размер не совпал: %d вместо %d", n, b.Size)
	}
	got := hex.EncodeToString(sum.Sum(nil))
	if b.SHA256 != "" && got != b.SHA256 {
		return 0, "", fmt.Errorf("контрольная сумма не совпала")
	}
	return n, got, nil
}

// importRestoredBook заводит книгу в каталоге: с файлом (dir != "") или
// только записью метаданных.
func importRestoredBook(ctx context.Context, st store.Store, b PassportBook, dir string, size int64) error {
	book := store.IngestBook{
		RelPath:     dir,
		BookPath:    dir,
		Filename:    b.ContentKey + bookExtFromName(b.File),
		Format:      b.Format,
		Size:        size,
		Title:       b.Title,
		Annotation:  b.Annotation,
		Lang:        b.Lang,
		DocDate:     b.DocDate,
		Authors:     b.Authors,
		SeriesTitle: b.Series,
		SeriesIndex: b.SeriesIndex,
		Genres:      b.Genres,
		Restricted:  b.Restricted,
		ContentKey:  b.ContentKey,
	}
	if book.Format == "" {
		book.Format = strings.TrimPrefix(bookExtFromName(b.File), ".")
	}
	_, err := st.ImportBook(ctx, book)
	return err
}

// findArchiveFile ищет запись архива по имени.
func findArchiveFile(zr *zip.ReadCloser, name string) *zip.File {
	for _, f := range zr.File {
		if f.Name == name {
			return f
		}
	}
	return nil
}

// bookExtFromName возвращает расширение файла книги по имени в архиве.
func bookExtFromName(name string) string {
	if i := strings.LastIndex(name, "."); i >= 0 {
		return strings.ToLower(name[i:])
	}
	return ".bin"
}
