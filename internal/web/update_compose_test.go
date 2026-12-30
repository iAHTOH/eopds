package web

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Проверяем запрос к Engine и запускаем полученный скрипт без доступа к Docker.
func TestDockerOTAComposeProject(t *testing.T) {
	dir := t.TempDir()
	project := filepath.Join(dir, "reader's project")
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(dir, "global.env")
	state := &fakeDockerState{
		composeLabels: map[string]string{
			"project":                  "library",
			"service":                  "ebook",
			"project.working_dir":      project,
			"project.config_files":     project + "/ebook.yml," + project + "/override.yml",
			"project.environment_file": global + "," + project + "/ebook.env",
		},
		created:      make(chan []byte, 1),
		createStatus: http.StatusCreated,
		startStatus:  http.StatusInternalServerError, // Не запускать наблюдателя.
	}
	api := newFakeDockerAPI(t, state)
	defer api.Close()
	srv := setupOTATest(t, api)
	if _, err := srv.startDockerOTA(t.Context(), true); err == nil || state.createCalls.Load() != 1 {
		t.Fatalf("ожидался вызов запуска helper: %v", err)
	}
	var req struct {
		Cmd        []string
		HostConfig struct {
			Mounts []struct {
				Type, Source, Target string
				ReadOnly             bool
			}
		}
	}
	if err := json.Unmarshal(<-state.created, &req); err != nil {
		t.Fatal(err)
	}
	foundGlobal := false
	for _, mount := range req.HostConfig.Mounts {
		if mount.Source == global && mount.Target == global && mount.Type == "bind" && mount.ReadOnly {
			foundGlobal = true
		}
		if mount.Source == dir {
			t.Error("нельзя открывать родительский каталог со всеми проектами")
		}
	}
	if !foundGlobal {
		t.Error("внешний global.env должен быть смонтирован отдельно для чтения")
	}
	const cli = `#!/bin/sh
printf '%s\n' "$@" >> "$TRACE"
case " $* " in
  *" ps -q "*) if [ -e "$TRACE.up" ]; then echo "$NEW_ID"; else echo "$OLD_ID"; fi ;;
  *" up -d "*) touch "$TRACE.up" ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(cli), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("OLD_ID", fakeDockerSelfID)
	for _, tc := range []struct{ id, phase string }{{"new", "done"}, {fakeDockerSelfID, "failed"}} {
		t.Run(tc.phase, func(t *testing.T) {
			trace := filepath.Join(dir, tc.phase)
			t.Setenv("TRACE", trace)
			t.Setenv("NEW_ID", tc.id)
			script := strings.ReplaceAll(req.Cmd[2], "/host/config/", srv.cfg.ConfigDir+"/")
			out, err := exec.CommandContext(t.Context(), "sh", "-c", script).CombinedOutput()
			if (err != nil) != (tc.phase == "failed") || readOTAStatus().Phase != tc.phase {
				t.Fatalf("итог %+v, ошибка %v: %s", readOTAStatus(), err, out)
			}
			data, err := os.ReadFile(trace)
			if err != nil {
				t.Fatal(err)
			}
			for _, action := range []string{"pull\nebook\n", "up\n-d\n--no-deps\nebook\n"} {
				before, _, ok := strings.Cut(string(data), action)
				if !ok {
					t.Fatalf("нет действия %q в %s", action, data)
				}
				args := strings.Split(before, "compose\n")
				opts := args[len(args)-1]
				for _, want := range []string{"-p\nlibrary\n", "-f\n" + project + "/ebook.yml\n-f\n" + project + "/override.yml\n",
					"--env-file\n" + global + "\n--env-file\n" + project + "/ebook.env\n"} {
					if !strings.Contains(opts, want) {
						t.Errorf("для %q потеряны параметры %q: %s", action, want, opts)
					}
				}
			}
		})
	}
}

func TestDockerOTARejectsMissingComposeFile(t *testing.T) {
	state := &fakeDockerState{createStatus: http.StatusBadRequest, composeLabels: map[string]string{"project.config_files": "/srv/a.yml,,/srv/b.yml"}}
	api := newFakeDockerAPI(t, state)
	defer api.Close()
	srv := setupOTATest(t, api)
	if _, err := srv.startDockerOTA(t.Context(), true); err == nil || state.createCalls.Load() != 0 {
		t.Fatalf("неполный список файлов: операция должна прерваться до создания helper: %v", err)
	}
}
