// Package backup делает резервные копии книг библиотеки.
//
// Копия — это набор томов: архивы books-NNNN.zip с файлами книг и
// паспортом (passport.json) внутри, а рядом — books-NNNN.json с кратким
// описанием тома (без пароля, чтобы состав копии был виден и без него).
//
// Тома неизменяемы: содержимое тома определяется набором книг в нём
// (ключ книги — её содержимое, см. internal/media/contentkey), поэтому
// новый прогон дописывает только новые книги, а не переписывает старые
// тома. Удалить устаревшие тома можно как обычные файлы.
//
// В паспорте каждой книги есть её ключ содержимого, метаданные и
// контрольная сумма файла: по ключу книга сопоставляется с библиотекой
// при восстановлении, по сумме проверяется целостность архива.
package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/alexmullins/zip"

	"github.com/iAHTOH/eopds/internal/store"
)

const (
	// FormatVersion — версия формата резервной копии.
	FormatVersion = 1
	// passportName — имя паспорта внутри архива тома.
	passportName = "passport.json"
	// booksPrefix — каталог с файлами книг внутри архива.
	booksPrefix = "books/"
	// DefaultVolumeBytes — предел размера тома по содержимому (1 ГБ).
	DefaultVolumeBytes = 1 << 30
	// DefaultVolumeBooks — предел числа книг в томе.
	DefaultVolumeBooks = 500
)

// Passport — оглавление тома резервной копии (passport.json в архиве).
type Passport struct {
	Version    int            `json:"version"`
	CreatedAt  time.Time      `json:"created_at"`
	AppVersion string         `json:"app_version,omitempty"`
	Instance   string         `json:"instance,omitempty"`
	Encrypted  bool           `json:"encrypted,omitempty"`
	Books      []PassportBook `json:"books"`
}

// PassportBook — одна книга в паспорте тома.
type PassportBook struct {
	ContentKey  string   `json:"content_key"`
	File        string   `json:"file"` // путь внутри архива
	Size        int64    `json:"size"`
	SHA256      string   `json:"sha256"`
	Format      string   `json:"format,omitempty"`
	Path        string   `json:"path,omitempty"` // исходный путь в библиотеке
	Filename    string   `json:"filename,omitempty"`
	Title       string   `json:"title,omitempty"`
	Annotation  string   `json:"annotation,omitempty"`
	Lang        string   `json:"lang,omitempty"`
	DocDate     string   `json:"doc_date,omitempty"`
	Restricted  bool     `json:"restricted,omitempty"`
	Authors     []string `json:"authors,omitempty"`
	Series      string   `json:"series,omitempty"`
	SeriesIndex int      `json:"series_index,omitempty"`
	Genres      []string `json:"genres,omitempty"`
}

// VolumeInfo — описание тома в books-NNNN.json (лежит рядом с архивом).
type VolumeInfo struct {
	Version     int       `json:"version"`
	CreatedAt   time.Time `json:"created_at"`
	AppVersion  string    `json:"app_version,omitempty"`
	Instance    string    `json:"instance,omitempty"`
	Archive     string    `json:"archive"`
	ArchiveSize int64     `json:"archive_size"`
	Encrypted   bool      `json:"encrypted,omitempty"`
	Books       int       `json:"books"`
	Bytes       int64     `json:"bytes"`
	Keys        []string  `json:"keys"` // ключи содержимого книг тома
}

// Options — параметры прогона резервного копирования.
type Options struct {
	Dir         string // каталог хранения копий
	VolumeBytes int64  // предел размера тома (0 — DefaultVolumeBytes)
	VolumeBooks int    // предел числа книг в томе (0 — DefaultVolumeBooks)
	Password    string // пароль архива; пусто — без шифрования
	Incremental bool   // копировать только книги, которых нет в готовых томах
	AppVersion  string
	Instance    string
	Now         time.Time
	// OnProgress вызывается после каждой скопированной книги.
	OnProgress func(copied int)
}

// Result — итог прогона.
type Result struct {
	Volumes      []VolumeInfo `json:"volumes"`
	BooksCopied  int          `json:"books_copied"`
	BooksSkipped int          `json:"books_skipped"`
	Failures     []string     `json:"failures,omitempty"`
}

// ErrPasswordNeeded — том зашифрован, а пароль не задан.
var ErrPasswordNeeded = errors.New("backup: архив зашифрован, нужен пароль")

// Run создаёт очередные тома резервной копии в каталоге opts.Dir.
// Уже существующие тома не изменяются: новая нумерация продолжает их.
func Run(ctx context.Context, st store.Store, opts Options) (Result, error) {
	var res Result
	if opts.Dir == "" {
		return res, errors.New("backup: не задан каталог хранения")
	}
	if opts.VolumeBytes <= 0 {
		opts.VolumeBytes = DefaultVolumeBytes
	}
	if opts.VolumeBooks <= 0 {
		opts.VolumeBooks = DefaultVolumeBooks
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now().UTC()
	}
	if err := os.MkdirAll(opts.Dir, 0o755); err != nil {
		return res, fmt.Errorf("backup: каталог хранения: %w", err)
	}

	known, next, err := scanVolumes(opts.Dir)
	if err != nil {
		return res, err
	}

	// Текущий том: пишем до предела, затем закрываем и начинаем новый.
	var cur *volumeWriter
	closeVolume := func() error {
		if cur == nil {
			return nil
		}
		info, err := cur.close(opts)
		if err != nil {
			return err
		}
		res.Volumes = append(res.Volumes, info)
		cur = nil
		return nil
	}
	defer func() {
		if cur != nil {
			_ = cur.abort()
		}
	}()

	var afterID int64
	for {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		books, err := st.ListBackupBooks(ctx, afterID, 200)
		if err != nil {
			return res, err
		}
		if len(books) == 0 {
			break
		}
		for i := range books {
			b := &books[i]
			afterID = b.ID
			if err := ctx.Err(); err != nil {
				return res, err
			}
			if b.ContentKey == "" {
				continue
			}
			if opts.Incremental && known[b.ContentKey] {
				res.BooksSkipped++
				continue
			}
			if cur != nil && (cur.books >= opts.VolumeBooks || cur.bytes >= opts.VolumeBytes) {
				if err := closeVolume(); err != nil {
					return res, err
				}
			}
			if cur == nil {
				next++
				cur, err = newVolumeWriter(opts.Dir, next, opts)
				if err != nil {
					return res, err
				}
			}
			added, err := cur.addBook(ctx, st, b)
			if err != nil {
				res.Failures = append(res.Failures, fmt.Sprintf("%s: %v", b.ContentKey, err))
				continue
			}
			if added {
				res.BooksCopied++
				known[b.ContentKey] = true
				if opts.OnProgress != nil {
					opts.OnProgress(res.BooksCopied)
				}
			}
		}
	}
	if err := closeVolume(); err != nil {
		return res, err
	}
	return res, nil
}

// volumeWriter пишет один том: архив с книгами и паспорт.
type volumeWriter struct {
	dir      string
	index    int
	zipPath  string
	tmpPath  string
	file     *os.File
	zw       *zip.Writer
	entries  []PassportBook
	bytes    int64
	books    int
	password string
}

func newVolumeWriter(dir string, index int, opts Options) (*volumeWriter, error) {
	name := fmt.Sprintf("books-%04d.zip", index)
	zipPath := filepath.Join(dir, name)
	tmpPath := zipPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("backup: создать том: %w", err)
	}
	return &volumeWriter{
		dir:      dir,
		index:    index,
		zipPath:  zipPath,
		tmpPath:  tmpPath,
		file:     f,
		zw:       zip.NewWriter(f),
		password: opts.Password,
	}, nil
}

// addBook копирует одну книгу в том. false — файла книги нет (пропуск).
func (v *volumeWriter) addBook(ctx context.Context, st store.Store, b *store.BackupBook) (bool, error) {
	src, err := st.BookFile(ctx, b.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return false, err
		}
		return false, err
	}
	defer src.Reader.Close()

	ext := bookExt(b)
	name := booksPrefix + b.ContentKey + ext
	var w io.Writer
	if v.password != "" {
		w, err = v.zw.Encrypt(name, v.password)
	} else {
		w, err = v.zw.Create(name)
	}
	if err != nil {
		return false, fmt.Errorf("backup: запись в том: %w", err)
	}
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, sum), src.Reader)
	if err != nil {
		return false, fmt.Errorf("backup: копирование %s: %w", b.ContentKey, err)
	}
	if n == 0 {
		return false, fmt.Errorf("backup: пустой файл %s", b.ContentKey)
	}
	v.entries = append(v.entries, PassportBook{
		ContentKey:  b.ContentKey,
		File:        name,
		Size:        n,
		SHA256:      hex.EncodeToString(sum.Sum(nil)),
		Format:      b.Format,
		Path:        b.Path,
		Filename:    b.Filename,
		Title:       b.Title,
		Annotation:  b.Annotation,
		Lang:        b.Lang,
		DocDate:     b.DocDate,
		Restricted:  b.Restricted,
		Authors:     b.Authors,
		Series:      b.Series,
		SeriesIndex: b.SeriesIndex,
		Genres:      b.Genres,
	})
	v.bytes += n
	v.books++
	return true, nil
}

// close дописывает паспорт, закрывает архив и переименовывает его на место.
func (v *volumeWriter) close(opts Options) (VolumeInfo, error) {
	var info VolumeInfo
	passport := Passport{
		Version:    FormatVersion,
		CreatedAt:  opts.Now,
		AppVersion: opts.AppVersion,
		Instance:   opts.Instance,
		Encrypted:  v.password != "",
		Books:      v.entries,
	}
	data, err := json.MarshalIndent(passport, "", "  ")
	if err != nil {
		_ = v.abort()
		return info, err
	}
	var w io.Writer
	if v.password != "" {
		w, err = v.zw.Encrypt(passportName, v.password)
	} else {
		w, err = v.zw.Create(passportName)
	}
	if err != nil {
		_ = v.abort()
		return info, err
	}
	if _, err := w.Write(data); err != nil {
		_ = v.abort()
		return info, err
	}
	if err := v.zw.Close(); err != nil {
		_ = v.abort()
		return info, err
	}
	if err := v.file.Sync(); err != nil {
		_ = v.abort()
		return info, err
	}
	if err := v.file.Close(); err != nil {
		_ = os.Remove(v.tmpPath)
		return info, err
	}
	if err := os.Rename(v.tmpPath, v.zipPath); err != nil {
		_ = os.Remove(v.tmpPath)
		return info, err
	}
	st, err := os.Stat(v.zipPath)
	if err != nil {
		return info, err
	}
	info = VolumeInfo{
		Version:     FormatVersion,
		CreatedAt:   opts.Now,
		AppVersion:  opts.AppVersion,
		Instance:    opts.Instance,
		Archive:     filepath.Base(v.zipPath),
		ArchiveSize: st.Size(),
		Encrypted:   v.password != "",
		Books:       v.books,
		Bytes:       v.bytes,
		Keys:        make([]string, 0, len(v.entries)),
	}
	for _, e := range v.entries {
		info.Keys = append(info.Keys, e.ContentKey)
	}
	// Описание тома рядом с архивом: видно состав копии без пароля.
	if data, err := json.MarshalIndent(info, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(v.dir, volumeInfoName(v.index)), data, 0o644)
	}
	return info, nil
}

// abort закрывает и удаляет недописанный том.
func (v *volumeWriter) abort() error {
	_ = v.zw.Close()
	_ = v.file.Close()
	_ = os.Remove(v.tmpPath)
	return nil
}

// volumeInfoName — имя файла описания тома (books-0001.json).
func volumeInfoName(index int) string {
	return fmt.Sprintf("books-%04d.json", index)
}

// scanVolumes читает готовые тома каталога: множество ключей книг в них и
// номер следующего тома.
func scanVolumes(dir string) (keys map[string]bool, next int, err error) {
	keys = make(map[string]bool)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return keys, 0, nil
		}
		return nil, 0, fmt.Errorf("backup: чтение каталога: %w", err)
	}
	indexes := make([]int, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "books-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		var index int
		if _, err := fmt.Sscanf(name, "books-%04d.json", &index); err != nil {
			continue
		}
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)
	for _, index := range indexes {
		data, err := os.ReadFile(filepath.Join(dir, volumeInfoName(index)))
		if err != nil {
			continue
		}
		var info VolumeInfo
		if err := json.Unmarshal(data, &info); err != nil {
			continue
		}
		for _, key := range info.Keys {
			keys[key] = true
		}
		if index > next {
			next = index
		}
	}
	return keys, next, nil
}

// bookExt возвращает расширение файла книги для имени внутри архива.
func bookExt(b *store.BackupBook) string {
	format := strings.ToLower(strings.TrimSpace(b.Format))
	if format != "" {
		return "." + strings.TrimPrefix(format, ".")
	}
	if i := strings.LastIndex(b.Filename, "."); i >= 0 {
		return strings.ToLower(b.Filename[i:])
	}
	return ".bin"
}
