package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLogLevelFromEnv(t *testing.T) {
	cases := []struct {
		env  string
		want string
	}{
		{"debug", LogLevelDebug},
		{"DEBUG", LogLevelDebug},
		{" warn ", LogLevelWarn},
		{"error", LogLevelError},
		{"info", LogLevelInfo},
		{"", LogLevelInfo},        // не задано — умолчание
		{"verbose", LogLevelInfo}, // опечатка — умолчание, без паники
		{"trace", LogLevelInfo},   // неизвестный уровень — умолчание
	}
	for _, c := range cases {
		t.Run(c.env, func(t *testing.T) {
			t.Setenv("EOPDS_LOG_LEVEL", c.env)
			cfg := Default()
			cfg.applyLogEnv()
			if cfg.LogLevel != c.want {
				t.Errorf("EOPDS_LOG_LEVEL=%q -> %q, ожидалось %q", c.env, cfg.LogLevel, c.want)
			}
		})
	}
}

func TestLogHTTPFlagFromEnv(t *testing.T) {
	cases := []struct {
		env  string
		want bool
	}{
		{"", false},
		{"true", true},
		{"1", true},
		{"false", false},
		{"0", false},
		{"нечто", false}, // мусор — остаётся выключенным
	}
	for _, c := range cases {
		t.Run(c.env, func(t *testing.T) {
			t.Setenv("EOPDS_LOG_HTTP", c.env)
			cfg := Default()
			cfg.applyLogEnv()
			if cfg.LogHTTPRequests != c.want {
				t.Errorf("EOPDS_LOG_HTTP=%q -> %v, ожидалось %v", c.env, cfg.LogHTTPRequests, c.want)
			}
		})
	}
}

func TestLogSectionInConfigFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	body := `{"db":{"type":"postgres","host":"h","port":5432,"name":"n","user":"u"},
	          "log":{"level":"debug","http":true}}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := Default()
	cfg.ConfigDir = dir
	if err := cfg.applyConfigFile(); err != nil {
		t.Fatalf("apply config file: %v", err)
	}
	if cfg.LogLevel != LogLevelDebug {
		t.Errorf("level = %q, ожидалось debug", cfg.LogLevel)
	}
	if !cfg.LogHTTPRequests {
		t.Error("http-лог должен быть включён")
	}

	// Сохранение умолчаний не должно создавать секцию log.
	plain := Config{DBType: DBPostgres, DBHost: "h", DBPort: 5432, DBName: "n", DBUser: "u",
		LogLevel: LogLevelInfo}
	if err := SaveConfigFile(dir, plain); err != nil {
		t.Fatalf("save: %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if containsKey(string(b), "\"log\"") {
		t.Errorf("секция log с умолчаниями не должна попадать в файл:\n%s", b)
	}

	// А отличие — должно.
	noisy := plain
	noisy.LogLevel = LogLevelDebug
	noisy.LogHTTPRequests = true
	if err := SaveConfigFile(dir, noisy); err != nil {
		t.Fatalf("save 2: %v", err)
	}
	b2, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !containsKey(string(b2), "\"log\"") {
		t.Errorf("секция log с отличиями должна быть сохранена:\n%s", b2)
	}
}

func containsKey(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
