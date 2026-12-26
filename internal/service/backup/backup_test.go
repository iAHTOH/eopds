package backup

import (
	"archive/zip"
	"bytes"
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
	// Время в имени — UTC.
	if res.Name != "20270501-120000.eopds" {
		t.Errorf("имя файла копии: %q, ожидалось 20270501-120000.eopds", res.Name)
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
	if err := os.WriteFile(filepath.Join(dir, "20200101-000000.eopds"), []byte("{не json"), 0o644); err != nil {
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

// Копия — zip-архив с расширением .eopds и одним файлом eopds-backup.json
// внутри; посторонние файлы каталога копиями не считаются.
func TestCopyIsZip(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	dir := t.TempDir()
	now := time.Date(2027, 5, 1, 12, 0, 0, 0, time.UTC)

	res, err := Create(ctx, st, Options{Dir: dir, Password: "", Now: now})
	if err != nil {
		t.Fatalf("создание копии: %v", err)
	}
	if !strings.HasSuffix(res.Name, ".eopds") {
		t.Fatalf("имя копии: %q, ожидалось расширение .eopds", res.Name)
	}
	arch, err := os.ReadFile(res.Path)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(arch), int64(len(arch)))
	if err != nil {
		t.Fatalf("копия не zip-архив: %v", err)
	}
	if len(zr.File) != 1 || zr.File[0].Name != innerName {
		t.Fatalf("содержимое архива: %+v", zr.File)
	}

	// Посторонние файлы каталога в список копий не попадают.
	for _, name := range []string{"notes.txt", "eopds-users-20200101-000000.json", "books-0001.zip"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("не копия"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	copies, err := List(dir)
	if err != nil || len(copies) != 1 || copies[0].Name != res.Name {
		t.Fatalf("список копий: %v %+v", err, copies)
	}
	issues, err := Verify(ctx, dir, "", nil)
	if err != nil {
		t.Fatalf("проверка копий: %v", err)
	}
	for _, is := range issues {
		if is.Level == "error" {
			t.Errorf("замечание-ошибка на нормальной копии: %+v", is)
		}
	}
}

// Битый архив и архив не от eopds: понятные ошибки чтения и замечания
// проверки, а не молчаливый пропуск.
func TestBrokenArchiveAndForeignZip(t *testing.T) {
	dir := t.TempDir()
	broken := "20210101-000000.eopds"
	if err := os.WriteFile(filepath.Join(dir, broken), []byte("PK\x03\x04мусор"), 0o644); err != nil {
		t.Fatal(err)
	}
	var foreign bytes.Buffer
	zw := zip.NewWriter(&foreign)
	w, err := zw.Create("readme.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("не наша копия")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	other := "20210102-000000.eopds"
	if err := os.WriteFile(filepath.Join(dir, other), foreign.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, _, err := Load(filepath.Join(dir, broken), ""); err == nil {
		t.Error("битый архив прочитан без ошибки")
	}
	_, _, err = Load(filepath.Join(dir, other), "")
	if err == nil || !strings.Contains(err.Error(), innerName) {
		t.Errorf("чужой архив: %v", err)
	}

	// Файл копии без архива (просто JSON) тоже не читается.
	plain := "20210103-000000.eopds"
	if err := os.WriteFile(filepath.Join(dir, plain), []byte(`{"format":"eopds-users"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(filepath.Join(dir, plain), ""); err == nil {
		t.Error("JSON без архива прочитан как копия")
	}
	_ = os.Remove(filepath.Join(dir, plain))

	issues, err := Verify(context.Background(), dir, "", nil)
	if err != nil {
		t.Fatalf("проверка: %v", err)
	}
	if len(issues) != 2 {
		t.Fatalf("замечаний: %d, ожидалось 2 (%+v)", len(issues), issues)
	}
	for _, is := range issues {
		if is.Level != "error" {
			t.Errorf("замечание не ошибка: %+v", is)
		}
	}

	// Список показывает оба файла с пометкой, что шапка не разобрана.
	copies, err := List(dir)
	if err != nil || len(copies) != 2 {
		t.Fatalf("список: %v %+v", err, copies)
	}
	for _, c := range copies {
		if c.Readable || c.Err == "" {
			t.Errorf("битая копия в списке: %+v", c)
		}
	}
}

// Имя копии: ГГГГММДД-ЧЧММСС.eopds (с номером при совпадении секунд);
// посторонние файлы копиями не считаются.
func TestIsCopyName(t *testing.T) {
	yes := []string{
		"20261223-135058.eopds",
		"20261223-135058-1.eopds",
	}
	no := []string{
		"notes.txt", "20261223-135058.zip", "20261223-135058.json",
		"eopds-users-20261223-135058.json", "eopds-users-20261223-135058.eopds",
		"копия.eopds", "eopds-backup.json", "20261223-135058",
		"../20261223-135058.eopds",
	}
	for _, n := range yes {
		if !IsCopyName(n) {
			t.Errorf("%q не признано копией", n)
		}
	}
	for _, n := range no {
		if IsCopyName(n) {
			t.Errorf("%q признано копией, а не должно", n)
		}
	}
	if got := DisplayName("20261223-135058.eopds"); got != "20261223-135058" {
		t.Errorf("DisplayName: %q", got)
	}
}

// Файлы из копии пишутся только в разрешённые каталоги avatars/ и branding/;
// выход из configDir, обратные слэши и симлинки отклоняются.
func TestWriteFilesAllowlistAndSymlinks(t *testing.T) {
	badPaths := []string{
		"../escape.txt",
		"covers/evil.txt",
		"avatars/../escape.txt",
		"branding/../../escape.txt",
		"/tmp/escape.txt",
		`avatars\\evil.txt`,
		"avatars",
		"avatars/",
	}
	for _, path := range badPaths {
		dir := t.TempDir()
		if n, err := writeFiles(dir, []store.SnapshotFile{{Path: path, Data: []byte("x")}}); err == nil {
			t.Errorf("путь %q принят (записано %d файлов)", path, n)
		}
		if _, ok := snapshotFilePath(path); ok {
			t.Errorf("snapshotFilePath принял опасный путь %q", path)
		}
	}

	// Обычные файлы в разрешённых каталогах записываются.
	good := t.TempDir()
	files := []store.SnapshotFile{
		{Path: "avatars/7.png", Data: []byte("PNG")},
		{Path: "branding/hero.jpg", Data: []byte("JPG")},
	}
	if n, err := writeFiles(good, files); err != nil || n != 2 {
		t.Fatalf("writeFiles хороших файлов: n=%d err=%v", n, err)
	}

	// Симлинк-каталог avatars/ не позволяет писать наружу.
	outside := t.TempDir()
	linkDir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(linkDir, "avatars")); err != nil {
		t.Skipf("symlink недоступен: %v", err)
	}
	if _, err := writeFiles(linkDir, []store.SnapshotFile{{Path: "avatars/7.png", Data: []byte("PNG")}}); err == nil {
		t.Fatal("запись через симлинк-каталог не отклонена")
	}
	if _, err := os.Stat(filepath.Join(outside, "7.png")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("файл записан наружу через симлинк-каталог: %v", err)
	}

	// Симлинк на месте целевого файла не перезаписывает его цель.
	target := t.TempDir()
	if err := os.MkdirAll(filepath.Join(target, "avatars"), 0o755); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("СЕКРЕТ"), 0o644); err != nil {
		t.Fatal(err)
	}
	fileLink := filepath.Join(target, "avatars", "7.png")
	if err := os.Symlink(outsideFile, fileLink); err != nil {
		t.Fatal(err)
	}
	if _, err := writeFiles(target, []store.SnapshotFile{{Path: "avatars/7.png", Data: []byte("Новое")}}); err == nil {
		t.Fatal("запись поверх симлинка не отклонена")
	}
	got, err := os.ReadFile(outsideFile)
	if err != nil || string(got) != "СЕКРЕТ" {
		t.Fatalf("цель симлинка изменена: %q (%v)", got, err)
	}
}

// Недопустимый путь в копии отклоняется до изменения БД.
func TestRestoreRejectsUnsafeFileBeforeDBA(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	if _, err := st.CreateRootAdmin(ctx, "root", "hash", "root@example.com"); err != nil {
		t.Fatalf("create root: %v", err)
	}
	data, err := st.UserDataDump(ctx)
	if err != nil {
		t.Fatal(err)
	}
	data.Files = []store.SnapshotFile{{Path: "covers/evil.txt", Data: []byte("x")}}
	raw, meta, err := encode(data, "")
	if err != nil {
		t.Fatal(err)
	}
	arch, err := packEnvelope(raw, meta.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "20270101-000000.eopds")
	if err := os.WriteFile(path, arch, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = Restore(ctx, st, RestoreOptions{
		Path:     path,
		Dir:      dir,
		FilesDir: t.TempDir(),
	}, nil)
	if err == nil {
		t.Fatal("Restore принял копию с файлом вне allowlist")
	}
	users, err := st.ListUsers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 || users[0].Username != "root" {
		t.Fatalf("пользователи изменились до отказа restore: %+v", users)
	}
}
