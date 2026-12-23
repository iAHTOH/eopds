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

	"github.com/alexmullins/zip"
)

// VerifyIssue — найденный дефект резервной копии.
type VerifyIssue struct {
	Volume  string `json:"volume"`
	Key     string `json:"key,omitempty"`
	Problem string `json:"problem"`
}

// VolumeFile — том, найденный в каталоге хранения.
type VolumeFile struct {
	Index   int
	Archive string // имя архива
	Info    VolumeInfo
	HasInfo bool // есть ли рядом books-NNNN.json
}

// ListVolumes перечисляет тома в каталоге хранения по возрастанию номера.
func ListVolumes(dir string) ([]VolumeFile, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("backup: чтение каталога: %w", err)
	}
	var volumes []VolumeFile
	for _, e := range entries {
		name := e.Name()
		if !filepath.IsAbs(name) && filepath.Ext(name) != ".zip" {
			continue
		}
		var index int
		if _, err := fmt.Sscanf(name, "books-%04d.zip", &index); err != nil {
			continue
		}
		v := VolumeFile{Index: index, Archive: name}
		if data, err := os.ReadFile(filepath.Join(dir, volumeInfoName(index))); err == nil {
			if err := json.Unmarshal(data, &v.Info); err == nil {
				v.HasInfo = true
			}
		}
		volumes = append(volumes, v)
	}
	sort.Slice(volumes, func(i, j int) bool { return volumes[i].Index < volumes[j].Index })
	return volumes, nil
}

// Verify проверяет целостность томов: для каждой книги в архиве
// пересчитывает SHA-256 и сверяет с паспортом, а также проверяет, что
// все книги из паспорта на месте.
func Verify(ctx context.Context, dir, password string, onProgress func(done, total int)) ([]VerifyIssue, error) {
	var issues []VerifyIssue
	volumes, err := ListVolumes(dir)
	if err != nil {
		return nil, err
	}
	if onProgress != nil {
		onProgress(0, len(volumes))
	}
	for i, v := range volumes {
		if err := ctx.Err(); err != nil {
			return issues, err
		}
		if !v.HasInfo {
			issues = append(issues, VerifyIssue{Volume: v.Archive, Problem: "нет описания тома (books-NNNN.json)"})
		}
		path := filepath.Join(dir, v.Archive)
		passport, err := readPassport(path, password)
		if err != nil {
			issues = append(issues, VerifyIssue{Volume: v.Archive, Problem: describeReadError(err)})
			if onProgress != nil {
				onProgress(i+1, len(volumes))
			}
			continue
		}
		issues = append(issues, verifyArchive(ctx, path, passport, password, v.Archive)...)
		if onProgress != nil {
			onProgress(i+1, len(volumes))
		}
	}
	return issues, nil
}

// describeReadError переводит частые ошибки чтения архива в понятный текст.
func describeReadError(err error) string {
	if errors.Is(err, ErrPasswordNeeded) {
		return "архив зашифрован, нужен пароль"
	}
	if errors.Is(err, zip.ErrAlgorithm) {
		return "неверный пароль"
	}
	return "не читается: " + err.Error()
}

// verifyArchive сверяет содержимое одного тома с его паспортом.
func verifyArchive(ctx context.Context, path string, passport Passport, password, volume string) []VerifyIssue {
	var issues []VerifyIssue
	zr, err := zip.OpenReader(path)
	if err != nil {
		return []VerifyIssue{{Volume: volume, Problem: describeReadError(err)}}
	}
	defer zr.Close()

	byFile := make(map[string]PassportBook, len(passport.Books))
	for _, b := range passport.Books {
		byFile[b.File] = b
	}
	seen := make(map[string]bool, len(passport.Books))
	for _, f := range zr.File {
		if f.Name == passportName {
			continue
		}
		if err := ctx.Err(); err != nil {
			return issues
		}
		entry, ok := byFile[f.Name]
		if !ok {
			issues = append(issues, VerifyIssue{Volume: volume, Problem: "лишний файл в архиве: " + f.Name})
			continue
		}
		seen[f.Name] = true
		if f.IsEncrypted() {
			if password == "" {
				issues = append(issues, VerifyIssue{Volume: volume, Key: entry.ContentKey, Problem: "архив зашифрован, нужен пароль"})
				continue
			}
			f.SetPassword(password)
		}
		rc, err := f.Open()
		if err != nil {
			issues = append(issues, VerifyIssue{Volume: volume, Key: entry.ContentKey, Problem: "файл не открывается: " + describeReadError(err)})
			continue
		}
		sum := sha256.New()
		n, err := io.Copy(sum, rc)
		_ = rc.Close()
		if err != nil {
			issues = append(issues, VerifyIssue{Volume: volume, Key: entry.ContentKey, Problem: "ошибка чтения: " + err.Error()})
			continue
		}
		if n != entry.Size {
			issues = append(issues, VerifyIssue{Volume: volume, Key: entry.ContentKey,
				Problem: fmt.Sprintf("размер не совпал: %d вместо %d", n, entry.Size)})
			continue
		}
		if got := hex.EncodeToString(sum.Sum(nil)); got != entry.SHA256 {
			issues = append(issues, VerifyIssue{Volume: volume, Key: entry.ContentKey,
				Problem: "контрольная сумма не совпала"})
		}
	}
	for _, b := range passport.Books {
		if !seen[b.File] {
			issues = append(issues, VerifyIssue{Volume: volume, Key: b.ContentKey, Problem: "файл отсутствует в архиве: " + b.File})
		}
	}
	return issues
}

// readPassport читает паспорт тома из архива.
func readPassport(zipPath, password string) (Passport, error) {
	var passport Passport
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return passport, err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != passportName {
			continue
		}
		if f.IsEncrypted() {
			if password == "" {
				return passport, ErrPasswordNeeded
			}
			f.SetPassword(password)
		}
		rc, err := f.Open()
		if err != nil {
			return passport, err
		}
		err = json.NewDecoder(rc).Decode(&passport)
		_ = rc.Close()
		if err != nil {
			return passport, fmt.Errorf("паспорт не читается: %w", err)
		}
		return passport, nil
	}
	return passport, errors.New("в архиве нет паспорта (" + passportName + ")")
}
