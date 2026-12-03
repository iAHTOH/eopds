package config

import (
	"testing"
	"time"
)

// TestResolveLibraryPath проверяет маппинг «хост-путь → контейнерный путь»:
// пользователь вводит абсолютный путь на хосте, а сканер/чтение файлов
// работают с точкой монтирования внутри контейнера (/books).
func TestResolveLibraryPath(t *testing.T) {
	cfg := Config{
		HostLib: "/srv/dev-disk-by-uuid-e831/e-Book",
		RootLib: "/books",
	}
	cases := []struct {
		in, want string
	}{
		// Точное совпадение корня → контейнерный корень.
		{"/srv/dev-disk-by-uuid-e831/e-Book", "/books"},
		// Вложенный путь: префикс заменяется, остаток сохраняется.
		{"/srv/dev-disk-by-uuid-e831/e-Book/authors/Ivanov", "/books/authors/Ivanov"},
		// Конечный слэш у ввода не мешает.
		{"/srv/dev-disk-by-uuid-e831/e-Book/", "/books/"},
		// Пробелы по краям обрезаются.
		{"  /srv/dev-disk-by-uuid-e831/e-Book/sub  ", "/books/sub"},
		// Путь вне хост-корня возвращается как есть (уже контейнерный).
		{"/books/other", "/books/other"},
		{"/data/books", "/data/books"},
		// Пустая строка → пусто.
		{"", ""},
	}
	for _, c := range cases {
		if got := cfg.ResolveLibraryPath(c.in); got != c.want {
			t.Errorf("ResolveLibraryPath(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestResolveLibraryPathNoMapping: если HostLib не задан (развёртывание без
// маппинга), путь возвращается без изменений.
func TestResolveLibraryPathNoMapping(t *testing.T) {
	cfg := Config{RootLib: "/books"}
	if got := cfg.ResolveLibraryPath("/some/host/path"); got != "/some/host/path" {
		t.Errorf("без HostLib путь не должен меняться, got %q", got)
	}
}

// TestLibraryRootResolves: LibraryRoot берёт первый путь сканирования и
// резолвит его в контейнерный.
func TestLibraryRootResolves(t *testing.T) {
	cfg := Config{
		HostLib:   "/srv/disk/e-Book",
		RootLib:   "/books",
		ScanPaths: []string{"/srv/disk/e-Book/more"},
	}
	if got := cfg.LibraryRoot(); got != "/books/more" {
		t.Errorf("LibraryRoot() = %q, want /books/more", got)
	}
	// Без заданных путей — контейнерный корень по умолчанию.
	empty := Config{RootLib: "/books"}
	if got := empty.LibraryRoot(); got != "/books" {
		t.Errorf("LibraryRoot() пустой = %q, want /books", got)
	}
}

// TestApplyUpdateEnv проверяет разбор ENV самообновления: период проверки
// (duration, 0 — выключено), учёт пре-релизов и токен GitHub.
func TestApplyUpdateEnv(t *testing.T) {
	cases := []struct {
		name     string
		interval string
		pre      string
		token    string
		wantInt  time.Duration
		wantPre  bool
		wantTok  string
	}{
		{"по умолчанию", "", "", "", DefaultUpdateCheckInterval, false, ""},
		{"явный интервал", "30m", "", "", 30 * time.Minute, false, ""},
		{"выключено нулём", "0", "", "", 0, false, ""},
		{"выключено 0s", "0s", "", "", 0, false, ""},
		{"пре-релизы", "6h", "true", "", 6 * time.Hour, true, ""},
		{"пре-релизы единицей", "", "1", "", DefaultUpdateCheckInterval, true, ""},
		{"токен", "", "", "ghp_x", DefaultUpdateCheckInterval, false, "ghp_x"},
		// Некорректные значения игнорируются — остаются значения по умолчанию.
		{"мусор в интервале", "шесть часов", "", "", DefaultUpdateCheckInterval, false, ""},
		{"отрицательный интервал", "-1h", "", "", DefaultUpdateCheckInterval, false, ""},
		{"мусор в bool", "", "yes-maybe", "", DefaultUpdateCheckInterval, false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("EOPDS_UPDATE_CHECK_INTERVAL", c.interval)
			t.Setenv("EOPDS_UPDATE_PRERELEASE", c.pre)
			t.Setenv("EOPDS_GITHUB_TOKEN", c.token)

			cfg := Default()
			cfg.applyUpdateEnv()
			if cfg.UpdateCheckInterval != c.wantInt {
				t.Errorf("UpdateCheckInterval = %v, want %v", cfg.UpdateCheckInterval, c.wantInt)
			}
			if cfg.UpdatePrerelease != c.wantPre {
				t.Errorf("UpdatePrerelease = %v, want %v", cfg.UpdatePrerelease, c.wantPre)
			}
			if cfg.GitHubToken != c.wantTok {
				t.Errorf("GitHubToken = %q, want %q", cfg.GitHubToken, c.wantTok)
			}
			if got, want := cfg.UpdatesEnabled(), c.wantInt > 0; got != want {
				t.Errorf("UpdatesEnabled = %v, want %v", got, want)
			}
		})
	}
}
