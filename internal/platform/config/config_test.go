package config

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

// Пользователь вводит путь хоста, а сканер работает с путём внутри контейнера.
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

func TestResolveLibraryPathNoMapping(t *testing.T) {
	cfg := Config{RootLib: "/books"}
	if got := cfg.ResolveLibraryPath("/some/host/path"); got != "/some/host/path" {
		t.Errorf("без HostLib путь не должен меняться, got %q", got)
	}
}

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

func TestPostgresDSNEscapingAndSSLMode(t *testing.T) {
	cfg := Config{
		DBHost: "db.example.com", DBPort: 5432, DBName: "my db",
		DBUser: "u@ser:1", DBPassword: "p@ss:w/ord?p#a%s s",
	}
	raw := cfg.PostgresDSN()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("DSN не разбирается как URL: %v (%s)", err, raw)
	}
	if u.Scheme != "postgres" {
		t.Fatalf("scheme = %q", u.Scheme)
	}
	if got := u.User.Username(); got != cfg.DBUser {
		t.Fatalf("username = %q, want %q", got, cfg.DBUser)
	}
	if got, _ := u.User.Password(); got != cfg.DBPassword {
		t.Fatalf("password = %q, want %q", got, cfg.DBPassword)
	}
	if got := strings.TrimPrefix(u.Path, "/"); got != cfg.DBName {
		t.Fatalf("db name = %q, want %q", got, cfg.DBName)
	}
	q := u.Query()
	if got := q.Get("sslmode"); got != "require" {
		t.Fatalf("sslmode для удалённого хоста по умолчанию = %q, want require", got)
	}
	if q.Get("default_query_exec_mode") != "exec" || q.Get("statement_cache_capacity") != "512" {
		t.Fatalf("потеряны параметры pgx: %v", q)
	}
	if strings.Contains(raw, "?sslmode=disable") || strings.Count(raw, "?") != 1 {
		t.Fatalf("неожиданный DSN: %s", raw)
	}

	cfg.DBSSLMode = "verify-full"
	if got := urlQuery(t, cfg.PostgresDSN(), "sslmode"); got != "verify-full" {
		t.Fatalf("явный sslmode = %q, want verify-full", got)
	}
	cfg.DBSSLMode = ""
	for _, host := range []string{"localhost", "127.0.0.1", "::1", "/var/run/postgresql"} {
		cfg.DBHost = host
		if got := urlQuery(t, cfg.PostgresDSN(), "sslmode"); got != "disable" {
			t.Fatalf("sslmode для %q = %q, want disable", host, got)
		}
	}
	cfg.DBHost = "db.example.com"
	cfg.DBSSLMode = "bogus"
	if got := urlQuery(t, cfg.PostgresDSN(), "sslmode"); got != "require" {
		t.Fatalf("некорректный sslmode должен откатываться к require, получено %q", got)
	}
}

func TestPostgresSSLModeFromEnv(t *testing.T) {
	t.Setenv("EOPDS_DB_TYPE", "postgres")
	t.Setenv("EOPDS_DB_SSLMODE", "verify-ca")
	cfg := Default()
	cfg.applyEnv()
	if cfg.DBSSLMode != "verify-ca" {
		t.Fatalf("DBSSLMode = %q, want verify-ca", cfg.DBSSLMode)
	}
}

func urlQuery(t *testing.T, raw, key string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return u.Query().Get(key)
}
