package web

import (
	"errors"
	"strings"
	"testing"
)

// TestHelperScript проверяет, что скрипт helper'а: делает pull (если задан),
// затем пишет prepared непосредственно перед up -d --no-deps и пишет результат.
func TestHelperScript(t *testing.T) {
	env := &dockerEnv{
		Service:     "eopds-go",
		ComposeFile: "/root/eopds/docker-compose.hnas.yml",
		WorkingDir:  "/root/eopds",
	}
	script := env.helperScript(env.ComposeFile, "/docker/eopds_test/.ota-status", "/docker/eopds_test/.ota-helper.log", true)
	for _, want := range []string{
		"write_status pulling",
		"write_status prepared",
		"COMPOSE_PROGRESS=json COMPOSE_ANSI=never docker compose -f '/root/eopds/docker-compose.hnas.yml' pull 'eopds-go'",
		"docker compose -f '/root/eopds/docker-compose.hnas.yml' up -d --no-deps 'eopds-go'",
		"write_status done",
		"write_status failed",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("скрипт не содержит %q:\n%s", want, script)
		}
	}
	// Порядок: prepared пишется ПОСЛЕ pull и ДО up -d. Если писать prepared
	// раньше pull, watcher оборвёт helper во время скачивания образа.
	pullAt := strings.Index(script, " pull ")
	prepAt := strings.Index(script, "write_status prepared")
	upAt := strings.Index(script, " up -d --no-deps ")
	if !(pullAt < prepAt && prepAt < upAt) {
		t.Errorf("порядок должен быть pull < prepared < up, получено pull=%d prepared=%d up=%d:\n%s",
			pullAt, prepAt, upAt, script)
	}
}

func TestOTADownloadTracksOnlyCompressedLayerBytes(t *testing.T) {
	first := `{"id":"a","text":"Downloading","current":25,"total":100}
{"id":"b","text":"Waiting"}
{"id":"cached","text":"Already exists"}
`
	if got := parseOTADownload(strings.NewReader(first)); got == nil || got.Current != 25 || got.Total != 0 {
		t.Fatalf("download with unknown size = %+v", got)
	}
	all := first + `{"id":"a","text":"Extracting","current":500,"total":1000}
{"id":"b","text":"Downloading","current":100,"total":200}
{"id":"service","status":"Working","text":"Pulling"}
incomplete plain log entry
`
	if got := parseOTADownload(strings.NewReader(all)); got == nil || got.Current != 200 || got.Total != 300 {
		t.Fatalf("download progress = %+v, want 200/300", got)
	}
}

// TestHelperScriptNoPull: без pull образ не тягнется, но up выполняется.
func TestHelperScriptNoPull(t *testing.T) {
	env := &dockerEnv{Service: "eopds-go", ComposeFile: "/p/docker-compose.yml", WorkingDir: "/p"}
	script := env.helperScript(env.ComposeFile, "/p/s", "/p/l", false)
	if strings.Contains(script, "pull") {
		t.Errorf("ожидался скрипт без pull:\n%s", script)
	}
	if !strings.Contains(script, " up -d --no-deps ") {
		t.Errorf("ожидался up:\n%s", script)
	}
}

// TestShellQuote проверяет экранирование одиночных кавычек и спецсимволов.
func TestShellQuote(t *testing.T) {
	cases := map[string]string{
		"abc":         "'abc'",
		"a b":         "'a b'",
		"it's":        `'it'\''s'`,
		"/a/b/c":      "'/a/b/c'",
		"$(rm -rf /)": `'$(rm -rf /)'`,
		"x;y":         "'x;y'",
	}
	for in, want := range cases {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, ожидалось %q", in, got, want)
		}
	}
}

// TestIsHex проверяет распознавание id контейнера.
func TestIsHex(t *testing.T) {
	cases := map[string]bool{
		"0123456789ab": true,
		"ABCDEF012345": true,
		"7de1859a4f47": true,
		"":             false,
		"xyz":          false,
		"0123456789g":  false,
	}
	for in, want := range cases {
		if got := isHex(in); got != want {
			t.Errorf("isHex(%q) = %v, ожидалось %v", in, got, want)
		}
	}
}

// TestParseEnvList проверяет разбор окружения контейнера.
func TestParseEnvList(t *testing.T) {
	env := parseEnvList([]string{"A=1", "B=x=y", "NOEQ"})
	if env["A"] != "1" || env["B"] != "x=y" {
		t.Errorf("неожиданный разбор: %#v", env)
	}
	if _, ok := env["NOEQ"]; ok {
		t.Errorf("строка без '=' не должна попадать в карту")
	}
}

// TestOTAErrorCode проверяет коды ошибок OTA для UI.
func TestOTAErrorCode(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{ErrDockerRunning, "busy"},
		{ErrLocalImage, "local_image"},
		{ErrDockerUnavailable, "no_socket"},
		{errors.New("другое"), "failed"},
	}
	for _, c := range cases {
		if got := otaErrorCode(c.err); got != c.want {
			t.Errorf("otaErrorCode(%v) = %q, ожидалось %q", c.err, got, c.want)
		}
	}
}

// TestTailLines проверяет хвост журнала.
func TestTailLines(t *testing.T) {
	in := "a\nb\nc\nd\n"
	if got := tailLines(in, 2); got != "c\nd" {
		t.Errorf("tailLines = %q", got)
	}
	if got := tailLines("only", 5); got != "only" {
		t.Errorf("tailLines = %q", got)
	}
}

// TestUpdateInContainerEnv: IN_CONTAINER=1 включает режим контейнера.
func TestUpdateInContainerEnv(t *testing.T) {
	t.Setenv("IN_CONTAINER", "1")
	if !updateInContainer() {
		t.Error("IN_CONTAINER=1 должен включать режим контейнера")
	}
}

// TestImageHasRepository: образы из реестра отличаются от локальных сборок.
func TestImageHasRepository(t *testing.T) {
	cases := map[string]bool{
		"ghcr.io/iahtoh/eopds:latest":  true,
		"docker.io/library/docker:cli": true,
		"eopds-go:test":                false,
		"eopds:dev":                    false,
		"<none>":                       false,
		"":                             false,
		"registry.local:5000/eopds":    true,
	}
	for in, want := range cases {
		if got := imageHasRepository(in); got != want {
			t.Errorf("imageHasRepository(%q) = %v, ожидалось %v", in, got, want)
		}
	}
}

// TestDockerOTAEnabledHost: вне контейнера OTA недоступна.
func TestDockerOTAEnabledHost(t *testing.T) {
	t.Setenv("IN_CONTAINER", "")
	if updateInContainer() {
		t.Skip("окружение похоже на контейнер")
	}
	srv := &Server{}
	if srv.dockerOTAEnabled() {
		t.Error("вне контейнера Docker OTA должна быть выключена")
	}
}
