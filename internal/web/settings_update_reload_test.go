package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/platform/version"
	selfupdater "github.com/iAHTOH/go-selfupdater"
)

func TestUpdateProgressBeforeButtons(t *testing.T) {
	srv := newUpdateTestServer(t, config.DefaultUpdateCheckInterval)
	t.Setenv("EOPDS_CONFIG_DIR", srv.cfg.ConfigDir)
	t.Setenv("IN_CONTAINER", "1")
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:1")
	t.Setenv("EOPDS_SELF_CONTAINER_ID", fakeDockerSelfID)
	t.Setenv("EOPDS_UPDATE_DOCKER", "1")
	r := httptest.NewRequest(http.MethodGet, "/settings?sec=updates", nil)
	data := srv.baseData(r)
	data["Sec"] = "updates"
	srv.updateData(r, data)
	data["UpdStatus"] = selfupdater.Status{InContainer: true, UpdateAvailable: true, LatestVersion: "1.2.3"}
	w := httptest.NewRecorder()
	srv.render(w, r, "settings", data)
	body := w.Body.String()
	progress := strings.Index(body, `id="upd-restart"`)
	apply := strings.Index(body, `id="upd-apply-form"`)
	if progress < 0 || apply < 0 || progress > apply {
		t.Errorf("индикатор должен идти до кнопки обновления: %d / %d", progress, apply)
	}
	if !strings.Contains(body, `data-instance="`+instanceID+`"`) || !strings.Contains(body, `data-previous="`+version.Version+`"`) {
		t.Error("для отслеживания без перехода нужны исходные процесс и версия")
	}
}

// После OTA меняется URL страницы, но ссылки префикса /static остаются рабочими.
func TestUpdatesPageWithCacheBustKeepsCSS(t *testing.T) {
	srv, _ := newTestServer(t)
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}

	// Адрес в точности повторяет перезагрузку после OTA:
	// sec=updates, lang, v=<метка времени>, якорь #version.
	for _, target := range []string{
		"/settings?sec=updates&lang=ru&v=1700000000000",
		"/settings?sec=updates&lang=ru&v=1700000000000&upd=applied",
	} {
		w := do(t, srv, http.MethodGet, target, nil, hdr)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: код %d, ожидался 200", target, w.Code)
		}
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("GET %s: Cache-Control = %q, want no-store", target, got)
		}
		html := w.Body.String()
		// Абсолютные ссылки: с ними ?v= в адресе страницы не ломает
		// подгрузку стилей из /static/.
		for _, want := range []string{
			`<link rel="stylesheet" href="/static/css/base.css?v=` + assetVersion() + `">`,
			`<link rel="stylesheet" href="/static/css/library.css?v=` + assetVersion() + `">`,
			`<link rel="stylesheet" href="/static/css/messages.css?v=` + assetVersion() + `">`,
		} {
			if !strings.Contains(html, want) {
				t.Fatalf("GET %s: в ответе нет %s", target, want)
			}
		}
		// Относительных ссылок на CSS в разметке быть не должно: именно они
		// при неудачном базовом адресе дают «страницу без стилей».
		if strings.Contains(html, `href="css/`) || strings.Contains(html, `href="/css/`) {
			t.Fatalf("GET %s: ссылка на CSS без /static/ префикса", target)
		}
		if strings.Contains(html, "<base ") {
			t.Fatalf("GET %s: неожиданный <base> в разметке", target)
		}
		// Тело страницы действительно отрисовано, а не ошибка/заглушка:
		// активный пункт навигации «Обновления» и общая шапка на месте.
		if !strings.Contains(html, `class="settings-nav-item active" aria-current="page"`) ||
			!strings.Contains(html, "/settings?sec=updates") {
			t.Fatalf("GET %s: страница настроек не отрисована", target)
		}
		if !strings.Contains(html, `class="topbar"`) {
			t.Fatalf("GET %s: в ответе нет шапки — страница отдана не целиком", target)
		}
	}
}

func TestUpdateProgressSurvivesPageReload(t *testing.T) {
	srv := newUpdateTestServer(t, config.DefaultUpdateCheckInterval)
	t.Setenv("EOPDS_CONFIG_DIR", srv.cfg.ConfigDir)
	t.Setenv("IN_CONTAINER", "1")
	t.Setenv("EOPDS_UPDATE_DOCKER", "1")
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:1")
	t.Setenv("EOPDS_SELF_CONTAINER_ID", "0123456789ab")
	if err := writeOTAStatus("pulling", ""); err != nil {
		t.Fatal(err)
	}
	path, log := otaLocalPaths()
	if err := os.WriteFile(log, []byte(`{"id":"layer","text":"Downloading","current":100,"total":200}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	w := do(t, srv, http.MethodGet, "/api/admin/update", nil, hdr)
	var status struct {
		OTA otaStatus `json:"ota"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || w.Code != http.StatusOK ||
		status.OTA.Origin != instanceID || status.OTA.Phase != "pulling" ||
		status.OTA.Download == nil || status.OTA.Download.Current != 100 || status.OTA.Download.Total != 200 {
		t.Fatalf("update status HTTP %d = %+v (%v)", w.Code, status.OTA, err)
	}
	page := do(t, srv, http.MethodGet, "/settings?sec=updates", nil, hdr)
	if !strings.Contains(page.Body.String(), `data-origin="`+instanceID+`"`) {
		t.Fatal("opening the page during a pull did not resume watching the update")
	}

	// The first request after replacement can reach the new process before
	// Compose has written its final status.
	if err := os.WriteFile(path, []byte("prepared\nprevious-process\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	page = do(t, srv, http.MethodGet, "/settings?sec=updates&upd=applied&from=previous-process", nil, hdr)
	html := page.Body.String()
	if page.Code != http.StatusOK || strings.Contains(html, `data-origin="`+instanceID+`"`) ||
		!strings.Contains(html, `data-current-version="`+version.String()+`"`) || !strings.Contains(html, "Update applied.") {
		t.Fatal("the replacement process did not render the completed update and its current version")
	}
}

func TestStaticCSSReachable(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, p := range []string{
		"/static/css/base.css",
		"/static/css/library.css",
		"/static/css/messages.css",
		"/static/css/base.css?v=1700000000000",
	} {
		w := do(t, srv, http.MethodGet, p, nil, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: код %d, ожидался 200", p, w.Code)
		}
		if w.Body.Len() == 0 {
			t.Fatalf("GET %s: пустое тело", p)
		}
	}
}

func TestThemeDeclaredBeforeStylesheets(t *testing.T) {
	srv, _ := newTestServer(t)
	for _, theme := range []string{"dark", "light"} {
		w := do(t, srv, http.MethodGet, "/?theme="+theme, nil, nil)
		page := w.Body.String()
		meta := strings.Index(page, `<meta name="color-scheme" content="`+theme+`">`)
		background := strings.Index(page, `background: var(--input-bg, Canvas)`)
		stylesheet := strings.Index(page, `<link rel="stylesheet"`)
		if w.Code != http.StatusOK || meta < 0 || background < meta || stylesheet < background {
			t.Fatalf("%s theme is missing its initial color scheme or canvas before CSS", theme)
		}
	}
}
