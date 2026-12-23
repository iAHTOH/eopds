package main

import (
	"io"
	"os"
	"strings"
	"testing"
)

// catchOutput перехватывает stdout на время вызова.
func catchOutput(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	callErr := fn()
	os.Stdout = old
	_ = w.Close()
	out, _ := io.ReadAll(r)
	_ = r.Close()
	return string(out), callErr
}

// eopds help печатает список команд в stdout и завершается без ошибки;
// неизвестная команда — ошибка (список уходит в stderr).
func TestHelpGoesToStdout(t *testing.T) {
	for _, arg := range []string{"help", "-h", "--help"} {
		out, err := catchOutput(t, func() error { return run([]string{arg}) })
		if err != nil {
			t.Errorf("%s: ошибка %v", arg, err)
		}
		for _, want := range []string{"serve", "scan", "backup", "demo-seed", "docs-epub", "version"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: в справке нет команды %s", arg, want)
			}
		}
	}
	out, err := catchOutput(t, func() error { return run([]string{"nope"}) })
	if err == nil {
		t.Fatal("неизвестная команда не дала ошибку")
	}
	if strings.Contains(out, "Команды:") {
		t.Error("список команд при ошибке попал в stdout, а должен в stderr")
	}
}
