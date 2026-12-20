package web

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/account/auth"
	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/store"
)

func TestDemoRolesAndRestrictions(t *testing.T) {
	ctx := t.Context()
	cfg := config.Config{DemoMode: true, DBType: config.DBSQLite,
		ConfigDir: t.TempDir(), DemoBaseURL: "https://demo.example"}
	cfg.DBPath = filepath.Join(cfg.ConfigDir, "test.sqlite")
	srv, err := New(cfg, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, cfg, nopMigrationLogger{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv.SetStore(st)
	admin := map[string]string{"Authorization": "Basic " + basicAuth("admin", "admin")}
	for _, name := range []string{"admin", "moderator", "reader"} {
		hash, err := auth.HashPassword(name)
		if err != nil {
			t.Fatal(err)
		}
		var id int64
		if name == "admin" {
			id, err = st.CreateRootAdmin(ctx, name, hash, "")
		} else {
			id, err = st.CreateManagedUser(ctx, name, "", hash, name, false)
		}
		if err != nil {
			t.Fatal(err)
		}
		csrf := getCSRF(t, srv, "/login", nil)
		w := doWithCookies(t, srv, http.MethodPost, "/login",
			url.Values{"demo_login": {name}}, csrfHdr(csrf), csrfCookieHTTP(csrf))
		if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Set-Cookie"), sessionCookie+"=") {
			t.Fatalf("one-click login for %s: %d %q", name, w.Code, w.Header().Get("Set-Cookie"))
		}
		for _, action := range []string{"delete", "role", "password", "active"} {
			route := fmt.Sprintf("/settings/users/%d/%s", id, action)
			if w := do(t, srv, http.MethodPost, route, nil, admin); w.Code != http.StatusForbidden {
				t.Fatalf("%s: status=%d", route, w.Code)
			}
		}
		hdr := map[string]string{"Authorization": "Basic " + basicAuth(name, name)}
		for _, route := range []string{"/settings/profile/password", "/settings/profile/logout-others"} {
			if w := do(t, srv, http.MethodPost, route, nil, hdr); w.Code != http.StatusForbidden {
				t.Fatalf("%s for %s: status=%d", route, name, w.Code)
			}
		}
	}
	for _, route := range []string{
		"/install", "/settings/scan-dirs", "/scan/run", "/settings/clear-library",
		"/settings/mail", "/settings/mail/test", "/settings/mail/verify", "/settings/telegram",
		"/settings/whatsapp", "/settings/update/apply", "/api/admin/update/apply",
		"/settings/general/base-url", "/settings/profile/avatar", "/settings/users/invite",
	} {
		if w := do(t, srv, http.MethodPost, route, nil, admin); w.Code != http.StatusForbidden {
			t.Fatalf("%s: status=%d", route, w.Code)
		}
	}
	w := do(t, srv, http.MethodPost, "/settings/users/create",
		url.Values{"username": {"visitor"}, "role": {"reader"}, "email": {"private@example.com"}}, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("create demo visitor: %d", w.Code)
	}
	user, err := st.GetUserByUsername(ctx, "visitor")
	if err != nil || user.Email != nil {
		t.Fatalf("temporary account email not discarded: %v", err)
	}
}
