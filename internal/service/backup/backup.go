// Package backup делает резервные копии пользовательских данных eopds.
//
// В копию попадает только то, что внесли люди и что нельзя получить
// повторным сканированием библиотеки: пользователи и их профили, полки,
// закладки, оценки, отзывы, прогресс чтения, история скачиваний, личные
// сообщения, привязки мессенджеров, приглашения и заявки, настройки,
// брендинг, ручные жанры. Книги и результаты сканирования (авторы, жанры
// справочника, серии, обложки, каталоги) в копию не входят.
//
// Ссылки на книги хранятся по ключу содержимого (content_key): после
// переустановки и сканирования идентификаторы книг будут другими, а ключ
// останется прежним. Книги едут скелетами (ключ, путь, имя файла), поэтому
// полки и закладки восстанавливаются сразу, а метаданные подтянет первое
// сканирование в ту же запись.
//
// Копия — один файл YYYYMMDD-HHMMSS.eopds, и это всегда zip-архив, есть
// пароль или нет: так копию не спутать с другим файлом. Внутри архива
// лежит eopds-backup.json с конвертом копии. По желанию конверт шифруется
// паролем (scrypt + AES-256-GCM); открытая шапка с датой, версией и
// объёмом данных остаётся снаружи шифрования, чтобы список копий был
// виден без пароля. В интерфейсе имя показывается без расширения: оно у
// всех копий одно.
package backup

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/scrypt"

	"github.com/iAHTOH/eopds/internal/store"
)

const (
	// FormatVersion — версия формата файла копии.
	FormatVersion = 1
	// fileSuffix — расширение файла копии: всегда zip-архив.
	fileSuffix = ".eopds"
	// innerName — имя файла с конвертом копии внутри архива.
	innerName = "eopds-backup.json"
	// maxArchiveBytes — предел распакованного конверта копии.
	maxArchiveBytes = 512 << 20
	// aad — привязка шифртекста к формату (защита от подмены).
	aad = "eopds-userdata-v1"
	// maxFileBytes — предел размера одного пользовательского файла (аватар).
	maxFileBytes = 16 << 20
	// maxFilesBytes — предел суммы пользовательских файлов в копии.
	maxFilesBytes = 256 << 20
)

// ErrPasswordNeeded — файл зашифрован, а пароль не задан или не подошёл.
var ErrPasswordNeeded = errors.New("backup: файл копии зашифрован, нужен пароль")

// Meta — открытая шапка копии: видна в списке без пароля.
type Meta struct {
	CreatedAt     time.Time `json:"created_at"`
	AppVersion    string    `json:"app_version,omitempty"`
	SchemaVersion int       `json:"schema_version,omitempty"`
	Instance      string    `json:"instance,omitempty"`
	Books         int       `json:"books,omitempty"`
	Rows          int       `json:"rows,omitempty"`
	Files         int       `json:"files,omitempty"`
}

// envelope — то, что лежит в файле копии.
type envelope struct {
	Format        string          `json:"format"`
	FormatVersion int             `json:"format_version"`
	Encrypted     bool            `json:"encrypted"`
	Meta          Meta            `json:"meta"`
	KDF           string          `json:"kdf,omitempty"`
	Salt          string          `json:"salt,omitempty"`
	Nonce         string          `json:"nonce,omitempty"`
	Data          string          `json:"data,omitempty"`
	Payload       json.RawMessage `json:"payload,omitempty"`
}

// Options — параметры создания копии.
type Options struct {
	Dir        string    // каталог хранения копий
	FilesDir   string    // каталог конфигурации: оттуда берутся аватары и брендинг
	Password   string    // пусто — без шифрования
	AppVersion string    // версия приложения
	Instance   string    // идентификатор процесса (для отчёта)
	Now        time.Time // время копии (для тестов)
}

// Result — итог создания копии.
type Result struct {
	Name      string    `json:"name"`
	Path      string    `json:"path"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
	Encrypted bool      `json:"encrypted"`
	Books     int       `json:"books"`
	Rows      int       `json:"rows"`
	Files     int       `json:"files"`
}

// Copy — описание файла копии в каталоге хранения.
type Copy struct {
	Name       string    `json:"name"`
	Size       int64     `json:"size"`
	CreatedAt  time.Time `json:"created_at"`
	Encrypted  bool      `json:"encrypted"`
	AppVersion string    `json:"app_version,omitempty"`
	Books      int       `json:"books"`
	Rows       int       `json:"rows"`
	Readable   bool      `json:"readable"` // шапка разобрана
	Err        string    `json:"error,omitempty"`
}

// Create собирает копию пользовательских данных и пишет её в файл.
func Create(ctx context.Context, st store.Store, opts Options) (Result, error) {
	var res Result
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if opts.Dir == "" {
		return res, errors.New("backup: не задан каталог хранения копий")
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now().UTC()
	}
	data, err := st.UserDataDump(ctx)
	if err != nil {
		return res, err
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	data.AppVersion = opts.AppVersion
	data.Instance = opts.Instance
	data.CreatedAt = opts.Now
	if data.Files, err = collectFiles(opts.FilesDir); err != nil {
		return res, err
	}
	if err := os.MkdirAll(opts.Dir, 0o755); err != nil {
		return res, fmt.Errorf("backup: каталог копий: %w", err)
	}
	// Время в имени — UTC: имя копии и есть её дата, отдельная колонка с
	// датой не нужна.
	stamp := opts.Now.UTC().Format("20060102-150405")
	name := stamp + fileSuffix
	path := filepath.Join(opts.Dir, name)
	// Если копия с таким именем уже есть (две за одну секунду) — добавляем
	// номер, чтобы не затирать предыдущую.
	for i := 1; ; i++ {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			break
		}
		name = fmt.Sprintf("%s-%d%s", stamp, i, fileSuffix)
		path = filepath.Join(opts.Dir, name)
	}
	raw, meta, err := encode(data, opts.Password)
	if err != nil {
		return res, err
	}
	arch, err := packEnvelope(raw, meta.CreatedAt)
	if err != nil {
		return res, err
	}
	if err := writeFileAtomic(path, arch); err != nil {
		return res, err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return res, err
	}
	res = Result{
		Name:      name,
		Path:      path,
		Size:      fi.Size(),
		CreatedAt: meta.CreatedAt,
		Encrypted: opts.Password != "",
		Books:     meta.Books,
		Rows:      meta.Rows,
		Files:     meta.Files,
	}
	return res, nil
}

// encode превращает снимок в содержимое файла копии.
func encode(data *store.UserData, password string) ([]byte, Meta, error) {
	meta := Meta{
		CreatedAt:     data.CreatedAt,
		AppVersion:    data.AppVersion,
		SchemaVersion: data.SchemaVersion,
		Instance:      data.Instance,
		Books:         data.BookCount(),
		Rows:          data.RowCount(),
		Files:         len(data.Files),
	}
	env := envelope{
		Format:        store.UserDataFormat,
		FormatVersion: FormatVersion,
		Encrypted:     password != "",
		Meta:          meta,
	}
	if password == "" {
		raw, err := json.Marshal(data)
		if err != nil {
			return nil, meta, fmt.Errorf("backup: сериализация: %w", err)
		}
		env.Payload = raw
	} else {
		raw, err := json.Marshal(data)
		if err != nil {
			return nil, meta, fmt.Errorf("backup: сериализация: %w", err)
		}
		salt := make([]byte, 16)
		if _, err := rand.Read(salt); err != nil {
			return nil, meta, err
		}
		key, err := scrypt.Key([]byte(password), salt, 1<<15, 8, 1, 32)
		if err != nil {
			return nil, meta, err
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, meta, err
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return nil, meta, err
		}
		nonce := make([]byte, gcm.NonceSize())
		if _, err := rand.Read(nonce); err != nil {
			return nil, meta, err
		}
		sealed := gcm.Seal(nil, nonce, raw, []byte(aad))
		env.KDF = "scrypt"
		env.Salt = base64.StdEncoding.EncodeToString(salt)
		env.Nonce = base64.StdEncoding.EncodeToString(nonce)
		env.Data = base64.StdEncoding.EncodeToString(sealed)
	}
	out, err := json.Marshal(env)
	if err != nil {
		return nil, meta, fmt.Errorf("backup: сериализация копии: %w", err)
	}
	return out, meta, nil
}

// packEnvelope укладывает конверт копии в zip-архив: копия всегда архив,
// поэтому файл копии одинаков по виду и с паролем, и без него.
func packEnvelope(raw []byte, now time.Time) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	h := &zip.FileHeader{Name: innerName, Method: zip.Deflate}
	if !now.IsZero() {
		h.Modified = now
	}
	w, err := zw.CreateHeader(h)
	if err != nil {
		return nil, fmt.Errorf("backup: архив копии: %w", err)
	}
	if _, err := w.Write(raw); err != nil {
		return nil, fmt.Errorf("backup: архив копии: %w", err)
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("backup: архив копии: %w", err)
	}
	return buf.Bytes(), nil
}

// unpackEnvelope достаёт конверт копии из архива .eopds. Файл не архив —
// это не копия.
func unpackEnvelope(raw []byte) ([]byte, error) {
	if !isZip(raw) {
		return nil, errors.New("backup: файл не является архивом копии .eopds")
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, fmt.Errorf("backup: архив копии повреждён: %w", err)
	}
	for _, f := range zr.File {
		if f.Name != innerName {
			continue
		}
		if f.UncompressedSize64 > maxArchiveBytes {
			return nil, errors.New("backup: конверт копии слишком велик")
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("backup: архив копии: %w", err)
		}
		defer rc.Close()
		data, err := io.ReadAll(io.LimitReader(rc, maxArchiveBytes))
		if err != nil {
			return nil, fmt.Errorf("backup: архив копии: %w", err)
		}
		return data, nil
	}
	return nil, fmt.Errorf("backup: в архиве нет файла %s: это не копия eopds", innerName)
}

// isZip — содержимое начинается с сигнатуры zip-архива.
func isZip(raw []byte) bool {
	return bytes.HasPrefix(raw, []byte("PK\x03\x04")) || bytes.HasPrefix(raw, []byte("PK\x05\x06"))
}

// decode разбирает файл копии (при необходимости расшифровывает).
func decode(raw []byte, password string) (*store.UserData, Meta, error) {
	raw, err := unpackEnvelope(raw)
	if err != nil {
		return nil, Meta{}, err
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, Meta{}, fmt.Errorf("backup: файл не похож на копию eopds: %w", err)
	}
	if env.Format != store.UserDataFormat {
		return nil, Meta{}, fmt.Errorf("backup: неизвестный формат файла %q", env.Format)
	}
	if env.FormatVersion != FormatVersion {
		return nil, Meta{}, fmt.Errorf("backup: версия формата %d не поддерживается (нужна %d)", env.FormatVersion, FormatVersion)
	}
	payload := env.Payload
	if env.Encrypted {
		if password == "" {
			return nil, env.Meta, ErrPasswordNeeded
		}
		if env.KDF != "scrypt" {
			return nil, env.Meta, fmt.Errorf("backup: неизвестный способ шифрования %q", env.KDF)
		}
		salt, err := base64.StdEncoding.DecodeString(env.Salt)
		if err != nil {
			return nil, env.Meta, fmt.Errorf("backup: соль: %w", err)
		}
		nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
		if err != nil {
			return nil, env.Meta, fmt.Errorf("backup: nonce: %w", err)
		}
		sealed, err := base64.StdEncoding.DecodeString(env.Data)
		if err != nil {
			return nil, env.Meta, fmt.Errorf("backup: данные: %w", err)
		}
		key, err := scrypt.Key([]byte(password), salt, 1<<15, 8, 1, 32)
		if err != nil {
			return nil, env.Meta, err
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, env.Meta, err
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return nil, env.Meta, err
		}
		if len(nonce) != gcm.NonceSize() {
			return nil, env.Meta, ErrPasswordNeeded
		}
		plain, err := gcm.Open(nil, nonce, sealed, []byte(aad))
		if err != nil {
			return nil, env.Meta, ErrPasswordNeeded
		}
		payload = plain
	}
	var data store.UserData
	if err := json.Unmarshal(payload, &data); err != nil {
		return nil, env.Meta, fmt.Errorf("backup: разбор данных копии: %w", err)
	}
	if data.Format != store.UserDataFormat {
		return nil, env.Meta, fmt.Errorf("backup: данные копии неизвестного формата %q", data.Format)
	}
	if env.Meta.CreatedAt.IsZero() {
		env.Meta.CreatedAt = data.CreatedAt
	}
	return &data, env.Meta, nil
}

// Load читает копию из файла. Для зашифрованной копии нужен пароль.
func Load(path, password string) (*store.UserData, Meta, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, Meta{}, fmt.Errorf("backup: чтение копии: %w", err)
	}
	return decode(raw, password)
}

// readMeta читает только шапку копии (без расшифровки данных).
func readMeta(path string) (Copy, error) {
	var c Copy
	info, err := os.Stat(path)
	if err != nil {
		return c, err
	}
	c.Name = info.Name()
	c.Size = info.Size()
	c.CreatedAt = info.ModTime()
	if !IsCopyName(info.Name()) {
		return c, fmt.Errorf("backup: %s не файл копии", info.Name())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	envRaw, err := unpackEnvelope(raw)
	if err != nil {
		c.Err = "не читается как копия"
		return c, nil
	}
	var env envelope
	if err := json.Unmarshal(envRaw, &env); err != nil {
		c.Err = "файл повреждён"
		return c, nil
	}
	if env.Format != store.UserDataFormat || env.FormatVersion != FormatVersion {
		c.Err = "неизвестный формат"
		return c, nil
	}
	c.Readable = true
	c.Encrypted = env.Encrypted
	c.AppVersion = env.Meta.AppVersion
	c.Books = env.Meta.Books
	c.Rows = env.Meta.Rows
	if !env.Meta.CreatedAt.IsZero() {
		c.CreatedAt = env.Meta.CreatedAt
	}
	return c, nil
}

// List возвращает копии из каталога хранения (новые сверху).
func List(dir string) ([]Copy, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []Copy
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !IsCopyName(name) {
			continue
		}
		c, err := readMeta(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].Name > out[j].Name
	})
	return out, nil
}

// IsCopyName — имя файла копии: ГГГГММДД-ЧЧММСС.eopds (с номером -N, если
// копий за одну секунду вышло несколько). Посторонние файлы каталога
// копиями не считаются.
func IsCopyName(name string) bool {
	if filepath.Base(name) != name {
		return false
	}
	rest, ok := strings.CutSuffix(name, fileSuffix)
	return ok && isStampName(rest)
}

// isStampName — основа имени копии: дата и время цифрами через дефис.
func isStampName(s string) bool {
	if len(s) < 8 {
		return false
	}
	digits := 0
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == '-':
		default:
			return false
		}
	}
	return digits >= 8
}

// DisplayName — имя копии без расширения: в интерфейсе расширение не нужно,
// оно одно и то же у всех копий.
func DisplayName(name string) string {
	return strings.TrimSuffix(name, filepath.Ext(name))
}

// collectFiles собирает пользовательские файлы из каталога конфигурации:
// аватары и картинки брендинга (логотип лежит в БД и едет с таблицей).
func collectFiles(configDir string) ([]store.SnapshotFile, error) {
	if configDir == "" {
		return nil, nil
	}
	var out []store.SnapshotFile
	var total int64
	for _, sub := range []string{"avatars", "branding"} {
		dir := filepath.Join(configDir, sub)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue // каталога нет — так и должно быть на чистой установке
		}
		for _, e := range entries {
			if e.IsDir() || e.Type()&os.ModeSymlink != 0 || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			info, err := e.Info()
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			if info.Size() > maxFileBytes {
				continue
			}
			if total+info.Size() > maxFilesBytes {
				break
			}
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				continue
			}
			total += int64(len(data))
			out = append(out, store.SnapshotFile{Path: sub + "/" + e.Name(), Data: data})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// snapshotFilePath проверяет путь файла из копии: разрешены только
// относительные пути внутри каталогов avatars/ и branding/ без перехода
// через .. и без обратных слэшей/нулевых байтов.
func snapshotFilePath(p string) (string, bool) {
	if p == "" || strings.ContainsAny(p, "\\\x00") || strings.HasPrefix(p, "/") {
		return "", false
	}
	parts := strings.Split(p, "/")
	if len(parts) < 2 || (parts[0] != "avatars" && parts[0] != "branding") {
		return "", false
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", false
		}
	}
	rel := filepath.FromSlash(p)
	if !filepath.IsLocal(rel) {
		return "", false
	}
	return rel, true
}

// checkSnapshotTarget проверяет, что ни один существующий компонент пути
// внутри configDir не является симлинком. При create=true недостающие
// каталоги создаются по одному с проверкой Lstat.
func checkSnapshotTarget(configDir, rel string, create bool) (string, error) {
	if configDir == "" {
		return "", errors.New("backup: не задан каталог конфигурации")
	}
	root, err := filepath.EvalSymlinks(configDir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if !create {
			root = filepath.Clean(configDir)
		} else {
			if err := os.MkdirAll(configDir, 0o755); err != nil {
				return "", err
			}
			root, err = filepath.EvalSymlinks(configDir)
			if err != nil {
				return "", err
			}
		}
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	cur := root
	for i, part := range parts {
		next := filepath.Join(cur, part)
		last := i == len(parts)-1
		fi, err := os.Lstat(next)
		if errors.Is(err, os.ErrNotExist) {
			if last || !create {
				cur = next
				continue
			}
			if err := os.Mkdir(next, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
				return "", err
			}
			fi, err = os.Lstat(next)
			if err != nil {
				return "", err
			}
		} else if err != nil {
			return "", err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("backup: путь содержит симлинк: %s", next)
		}
		if last {
			if !fi.Mode().IsRegular() {
				return "", fmt.Errorf("backup: цель не обычный файл: %s", next)
			}
		} else if !fi.IsDir() {
			return "", fmt.Errorf("backup: компонент пути не каталог: %s", next)
		}
		cur = next
	}
	return filepath.Join(root, rel), nil
}

// validateFiles заранее проверяет все пути файлов копии и симлинки в
// целевом каталоге, чтобы не начать восстановление с заведомо плохим файлом.
func validateFiles(configDir string, files []store.SnapshotFile) error {
	if configDir == "" || len(files) == 0 {
		return nil
	}
	for _, f := range files {
		rel, ok := snapshotFilePath(f.Path)
		if !ok {
			return fmt.Errorf("backup: недопустимый путь файла %q", f.Path)
		}
		if _, err := checkSnapshotTarget(configDir, rel, false); err != nil {
			return fmt.Errorf("backup: файл %q: %w", f.Path, err)
		}
	}
	return nil
}

// writeFiles возвращает пользовательские файлы из копии в каталог
// конфигурации (одноимённые файлы перезаписываются). Разрешены только
// каталоги avatars/ и branding/, симлинки в пути запрещены.
func writeFiles(configDir string, files []store.SnapshotFile) (int, error) {
	if configDir == "" || len(files) == 0 {
		return 0, nil
	}
	if err := validateFiles(configDir, files); err != nil {
		return 0, err
	}
	written := 0
	for _, f := range files {
		rel, ok := snapshotFilePath(f.Path)
		if !ok {
			return written, fmt.Errorf("backup: недопустимый путь файла %q", f.Path)
		}
		full, err := checkSnapshotTarget(configDir, rel, true)
		if err != nil {
			return written, fmt.Errorf("backup: файл %q: %w", f.Path, err)
		}
		if err := writeFileAtomic(full, f.Data); err != nil {
			return written, err
		}
		written++
	}
	return written, nil
}

// writeFileAtomic пишет файл через временный: недописанный файл не должен
// выглядеть как готовая копия. Временный файл создаётся эксклюзивно
// (O_EXCL) в целевом каталоге и заменяет цель атомарным rename, поэтому
// существующий симлинк не становится целью записи.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("backup: запись копии: %w", err)
	}
	tmp := f.Name()
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(tmp)
	}
	if err := f.Chmod(0o644); err != nil {
		cleanup()
		return fmt.Errorf("backup: права временного файла: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("backup: запись копии: %w", err)
	}
	if err := f.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("backup: запись копии: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("backup: запись копии: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("backup: сохранение копии: %w", err)
	}
	return nil
}
