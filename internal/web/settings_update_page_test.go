package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/platform/version"
)

func TestDockerOTARestartWithoutVersionChange(t *testing.T) {
	srv := newUpdateTestServer(t, 0)
	r := httptest.NewRequest(http.MethodGet, "/settings?sec=updates&upd=applied&from=old&previous="+url.QueryEscape(version.Version), nil)
	data := map[string]any{}
	srv.updateData(r, data)
	if data["UpdFlash"] != "unchanged" {
		t.Fatalf("перезапуск прежней версии принят за обновление: %v", data["UpdFlash"])
	}
}

func TestDockerOTAMissingSocketHint(t *testing.T) {
	t.Setenv("IN_CONTAINER", "1")
	t.Setenv("DOCKER_HOST", "unix:///missing/docker.sock")
	t.Setenv("EOPDS_UPDATE_DOCKER", "")
	srv := newUpdateTestServer(t, 0)
	data := map[string]any{}
	srv.updateData(httptest.NewRequest(http.MethodGet, "/settings?sec=updates", nil), data)
	if data["UpdDockerOTA"] != false || data["UpdDockerIssue"] != "no_socket" {
		t.Fatalf("не показана причина недоступности Docker OTA: %v", data["UpdDockerIssue"])
	}
}

func TestUpdatesPageLayout(t *testing.T) {
	h, err := templatesFS.ReadFile("templates/settings.html")
	if err != nil {
		t.Fatalf("read template: %v", err)
	}
	_, tail, ok := strings.Cut(string(h), `{{define "settings_updates"}}`)
	if !ok {
		t.Fatal("нет шаблона раздела обновлений")
	}
	html, _, _ := strings.Cut(tail, `{{define "`)
	for _, want := range []string{
		`<button type="button" class="btn" id="upd-notes-toggle"`,
		`aria-controls="upd-notes" aria-expanded="false"`,
		`<div class="upd-notes" id="upd-notes">`,
		`class="upd-notes-item"`,
		`class="upd-notes-body"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("в шаблоне нет %q", want)
		}
	}
	if strings.Contains(html, "<details") || strings.Contains(html, "<summary") {
		t.Fatal("панель не должна быть <details>/<summary>: нужна обычная кнопка")
	}

	// Страница «Обновления» открывается у администратора (код 200).
	srv, _ := newTestServer(t)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	if w := do(t, srv, http.MethodGet, "/settings?sec=updates", nil, hdr); w.Code != http.StatusOK {
		t.Fatalf("GET /settings?sec=updates: %d", w.Code)
	}
}
