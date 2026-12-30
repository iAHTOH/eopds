package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"

	selfupdater "github.com/iAHTOH/go-selfupdater"
)

type githubReleasesTransport struct {
	tag  string
	fail bool
}

func (t githubReleasesTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if t.fail {
		return nil, errors.New("network down")
	}
	asset := fmt.Sprintf("eopds_1.0.1_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	body := fmt.Sprintf(`[{"id":1,"tag_name":"v%s","name":"v%s","draft":false,"prerelease":false,"published_at":"2026-12-30T00:00:00Z","html_url":"https://example.test/release","assets":[{"id":1,"name":%q,"size":10,"browser_download_url":"https://example.test/eopds.tgz"},{"id":2,"name":"checksums.txt","size":10,"browser_download_url":"https://example.test/checksums.txt"}]}]`, t.tag, t.tag, asset)
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    r,
	}, nil
}

// После «Проверить обновления» сервер не должен возвращать якорь #version:
// иначе браузер прокручивает страницу к самому низу вместо возврата на место.
func TestUpdatePageCheckRedirectHasNoHash(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	oldTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = oldTransport })

	cases := []struct {
		name string
		tag  string
		fail bool
		want string
	}{
		{name: "found", tag: "1.0.1", want: "upd=found"},
		{name: "latest", tag: "1.0.0", want: "upd=latest"},
		{name: "failed", fail: true, want: "upd=failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			http.DefaultTransport = githubReleasesTransport{tag: tc.tag, fail: tc.fail}
			srv := newUpdateTestServer(t, 0)
			upd, err := selfupdater.New(selfupdater.Config{
				CurrentVersion: "1.0.0",
				RepoOwner:      updateRepoOwner,
				RepoName:       updateRepoName,
				AssetPrefix:    updateAssetPrefix,
				CheckInterval:  time.Hour,
				Logger:         discardLogger(),
			})
			if err != nil {
				t.Fatalf("new updater: %v", err)
			}
			srv.updater = upd

			hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
			w := do(t, srv, http.MethodPost, "/settings/update/check", nil, hdr)
			if w.Code != http.StatusSeeOther {
				t.Fatalf("ожидался 303, получено %d", w.Code)
			}
			loc := w.Header().Get("Location")
			if !strings.Contains(loc, tc.want) {
				t.Errorf("Location = %q, ожидалось %q", loc, tc.want)
			}
			if hash := strings.IndexByte(loc, '#'); hash >= 0 {
				t.Errorf("Location = %q содержит якорь %q — страница прыгнет вниз", loc, loc[hash:])
			}
		})
	}
}
