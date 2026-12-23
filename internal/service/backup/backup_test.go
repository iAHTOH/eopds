package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/store"
)

// openTestStore открывает пустую SQLite-базу для проверки копий.
func openTestStore(t *testing.T) store.Store {
	t.Helper()
	cfg := config.Config{
		DBType:  config.DBSQLite,
		DBPath:  "file:bk" + strings.ReplaceAll(t.Name(), "/", "_") + "?mode=memory&cache=shared",
		RootLib: t.TempDir(),
	}
	st, err := store.Open(context.Background(), cfg, testLogger{})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// testLogger молча принимает сообщения миграций.
type testLogger struct{}

func (testLogger) Infof(string, string, ...any)  {}
func (testLogger) Debugf(string, string, ...any) {}

// Копия: файл создаётся, читается, пароль шифрует и требуется при чтении.
func TestCreateLoadEncrypted(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	dir := t.TempDir()
	filesDir := t.TempDir()
	now := time.Date(2027, 5, 1, 12, 0, 0, 0, time.UTC)

	res, err := Create(ctx, st, Options{
		Dir: dir, FilesDir: filesDir, Password: "секрет",
		AppVersion: "9.9.9", Now: now,
	})
	if err != nil {
		t.Fatalf("создание копии: %v", err)
	}
	if !res.Encrypted || res.Size == 0 {
		t.Fatalf("итог создания: %+v", res)
	}
	if !strings.HasPrefix(res.Name, filePrefix) || !strings.HasSuffix(res.Name, fileSuffix) {
		t.Errorf("имя файла копии: %q", res.Name)
	}

	// Без пароля содержимое не прочитать.
	_, _, err = Load(res.Path, "")
	if !errors.Is(err, ErrPasswordNeeded) {
		t.Errorf("без пароля: %v, ожидалась ErrPasswordNeeded", err)
	}
	// Неверный пароль — тоже.
	if _, _, err = Load(res.Path, "не тот"); !errors.Is(err, ErrPasswordNeeded) {
		t.Errorf("с неверным паролем: %v, ожидалась ErrPasswordNeeded", err)
	}
	// Верный пароль — данные на месте.
	data, meta, err := Load(res.Path, "секрет")
	if err != nil {
		t.Fatalf("чтение копии: %v", err)
	}
	if data.Format != store.UserDataFormat || len(data.Tables) == 0 {
		t.Fatalf("данные копии: %+v", data)
	}
	if meta.AppVersion != "9.9.9" {
		t.Errorf("версия в шапке: %q", meta.AppVersion)
	}
	if !meta.CreatedAt.Equal(now) {
		t.Errorf("время копии: %v, ожидалось %v", meta.CreatedAt, now)
	}

	// Список копий виден без пароля: файл и объём данных.
	copies, err := List(dir)
	if err != nil || len(copies) != 1 {
		t.Fatalf("список копий: %v %v", copies, err)
	}
	if !copies[0].Encrypted || !copies[0].Readable || copies[0].Err != "" {
		t.Errorf("описание копии: %+v", copies[0])
	}

	// Вторая копия в ту же секунду не затирает первую.
	res2, err := Create(ctx, st, Options{Dir: dir, FilesDir: filesDir, Now: now})
	if err != nil {
		t.Fatalf("вторая копия: %v", err)
	}
	if res2.Name == res.Name {
		t.Errorf("вторая копия затёрла первую: %q", res2.Name)
	}
}

// Пользовательские файлы (аватары, брендинг) едут в копии и возвращаются
// при восстановлении.
func TestFilesTravelWithCopy(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	dir := t.TempDir()
	filesDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(filesDir, "avatars"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filesDir, "avatars", "7.png"), []byte("PNGDATA"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Create(ctx, st, Options{Dir: dir, FilesDir: filesDir, Now: time.Now().UTC()})
	if err != nil {
		t.Fatalf("создание копии: %v", err)
	}
	data, _, err := Load(res.Path, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Files) != 1 || data.Files[0].Path != "avatars/7.png" {
		t.Fatalf("файлы в копии: %+v", data.Files)
	}

	// Восстановление в чистый каталог конфигурации возвращает файл.
	fresh := t.TempDir()
	n, err := writeFiles(fresh, data.Files)
	if err != nil || n != 1 {
		t.Fatalf("возврат файлов: %d %v", n, err)
	}
	got, err := os.ReadFile(filepath.Join(fresh, "avatars", "7.png"))
	if err != nil || string(got) != "PNGDATA" {
		t.Fatalf("файл после восстановления: %q %v", got, err)
	}
}

// Проверка копий: испорченный файл даёт замечание-ошибку, зашифрованная
// без пароля — замечание-предупреждение.
func TestVerifyFindsBrokenCopy(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	dir := t.TempDir()
	if _, err := Create(ctx, st, Options{Dir: dir, Password: "pw", Now: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	// Подпортим файл: он перестанет разбираться как копия.
	if err := os.WriteFile(filepath.Join(dir, "eopds-users-20200101-000000.json"), []byte("{не json"), 0o644); err != nil {
		t.Fatal(err)
	}
	issues, err := Verify(ctx, dir, "", nil)
	if err != nil {
		t.Fatalf("проверка: %v", err)
	}
	var sawWarn, sawErr bool
	for _, is := range issues {
		switch is.Level {
		case "warn":
			sawWarn = true
		case "error":
			sawErr = true
		}
	}
	if !sawWarn {
		t.Errorf("нет предупреждения о зашифрованной копии без пароля: %+v", issues)
	}
	if !sawErr {
		t.Errorf("нет замечания об испорченном файле: %+v", issues)
	}
	// С паролем испорченный файл всё равно остаётся ошибкой, а нормальная
	// копия проверяется без замечаний.
	issues, err = Verify(ctx, dir, "pw", nil)
	if err != nil {
		t.Fatalf("проверка с паролем: %v", err)
	}
	for _, is := range issues {
		if strings.Contains(is.File, "20200101") && is.Level != "error" {
			t.Errorf("испорченный файл: %+v", is)
		}
	}
}
