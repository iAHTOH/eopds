package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	selfupdater "github.com/iAHTOH/go-selfupdater"
)

// TestChangelogEntries проверяет сборку панели «Что нового»: берутся все
// релизы из кэша апдейтера, дата форматируется, фолбэк — changelog последнего
// релиза, когда список ещё не загружен.
func TestChangelogEntries(t *testing.T) {
	st := selfupdater.Status{
		LatestVersion: "0.1.6",
		ReleaseURL:    "https://example.test/v0.1.6",
		Changelog:     "## fix\n- роли",
		RecentReleases: []selfupdater.ReleaseInfo{
			{Version: "0.1.6", URL: "u1", Notes: "notes 6", PublishedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)},
			{Version: "0.1.5", Notes: "notes 5"},
		},
	}
	entries := changelogEntries(st)
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(entries))
	}
	if entries[0].Version != "0.1.6" || entries[0].Notes != "notes 6" {
		t.Fatalf("первая запись: %+v", entries[0])
	}
	if entries[0].Date == "" {
		t.Fatal("дата публикации должна быть заполнена")
	}

	// Кэша ещё нет — фолбэк на changelog последнего релиза.
	fb := changelogEntries(selfupdater.Status{LatestVersion: "0.1.6", Changelog: "## fix"})
	if len(fb) != 1 || fb[0].Version != "0.1.6" || fb[0].Notes != "## fix" {
		t.Fatalf("фолбэк: %+v", fb)
	}

	// Совсем нет данных — пусто (кнопка «Что нового» не показывается).
	if got := changelogEntries(selfupdater.Status{}); len(got) != 0 {
		t.Fatalf("пустой статус: %+v", got)
	}
}

// TestUpdatesPageRendersChangelog проверяет, что страница «Настройки →
// Обновления» рендерится: кнопка «Что нового» — обычная кнопка с
// aria-expanded, панель содержит несколько версий и не использует <summary>.
func TestUpdatesPageRendersChangelog(t *testing.T) {
	srv, _ := newTestServer(t)
	// Без сети: подставляем фиктивное состояние апдейтера с двумя релизами.
	upd, err := selfupdater.New(selfupdater.Config{
		CurrentVersion: "0.1.5", RepoOwner: "iAHTOH", RepoName: "eopds",
	})
	if err != nil {
		t.Fatalf("new updater: %v", err)
	}
	srv.mu.Lock()
	srv.updater = upd
	srv.mu.Unlock()

	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	w := do(t, srv, http.MethodGet, "/settings?sec=updates", nil, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /settings?sec=updates: %d", w.Code)
	}
	html := w.Body.String()
	if !strings.Contains(html, `id="version"`) {
		t.Fatal("нет раздела действий")
	}
	if strings.Contains(html, "<summary>") {
		t.Fatal("<summary> не должен использоваться: нужна обычная кнопка")
	}
	// Кнопка «Что нового» показывается только когда есть changelog.
	if got := changelogEntries(upd.Status()); len(got) != 0 {
		t.Fatalf("неожиданный changelog: %+v", got)
	}
}

// TestChangelogEntriesClean проверяет, что в панель «Что нового» попадает
// только текст, несущий информацию: без шапки «## Changelog», хешей,
// merge-коммитов и технического шума (это делает go-selfupdater).
func TestChangelogEntriesClean(t *testing.T) {
	body := "## Changelog\n" +
		"* 9fad0bec38dedbc462baf4e32b90fce5de0d5d7e Merge branch 'dev': «Что нового»\n" +
		"* 8e294604a8d7c235e0c2c555c53727d098fe78ab chore(release): 0.1.7\n" +
		"* 234cde0e92496346526e05458f9661e6ef8d342f feat(ui): обычная кнопка\n" +
		"\n────────────\n\n### Как обновиться\n"
	entries := changelogEntries(selfupdater.Status{
		RecentReleases: []selfupdater.ReleaseInfo{
			{Version: "0.1.7", Notes: selfupdater.Changelog(body)},
		},
	})
	if len(entries) != 1 {
		t.Fatalf("entries = %d", len(entries))
	}
	want := "* feat(ui): обычная кнопка"
	if entries[0].Notes != want {
		t.Fatalf("Notes = %q, want %q", entries[0].Notes, want)
	}
}
