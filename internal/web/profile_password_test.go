package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/account/auth"
	"github.com/iAHTOH/eopds/internal/store"
)

// Смена собственного пароля отзывает остальные сессии, но сохраняет текущую,
// а смена пароля и отзыв сессий выполняются атомарно.
func TestPasswordChangeRevokesOtherSessions(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	root, err := st.GetUserByUsername(ctx, "root")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.(*store.DBStore).DB().ExecContext(ctx,
		"UPDATE users SET must_change_password = 1 WHERE id = ?", root.ID); err != nil {
		t.Fatal(err)
	}
	for _, sid := range []string{"current-session", "other-session"} {
		if err := st.CreateSession(ctx, sid, root.ID, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	tok := "profile-csrf-token"
	csrfCookie := &http.Cookie{Name: csrfCookieName, Value: csrfCookieValue(tok, root.ID)}
	current := &http.Cookie{Name: sessionCookie, Value: "current-session"}
	w := doWithCookies(t, srv, http.MethodPost, "/settings/profile/password", url.Values{
		"old_password":     {"password"},
		"new_password":     {"new-password-123"},
		"confirm_password": {"new-password-123"},
	}, map[string]string{csrfHeaderName: tok}, csrfCookie, current)
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "/settings/profile") {
		t.Fatalf("password change: %d %q %s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	u, err := st.GetUserByID(ctx, root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if u.MustChangePassword {
		t.Fatal("must_change_password должен быть снят")
	}
	if ok, err := auth.VerifyPassword("new-password-123", u.PasswordHash); err != nil || !ok {
		t.Fatalf("новый пароль не сохранён: %v", err)
	}
	if _, err := st.GetSessionUser(ctx, "current-session"); err != nil {
		t.Fatalf("текущая сессия должна остаться активной: %v", err)
	}
	if _, err := st.GetSessionUser(ctx, "other-session"); err == nil {
		t.Fatal("остальные сессии должны быть отозваны после смены пароля")
	}
}

// При ошибке отзыва сессий пароль не должен измениться (единая транзакция).
func TestPasswordChangeRollbackWhenSessionRevokeFails(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	root, err := st.GetUserByUsername(ctx, "root")
	if err != nil {
		t.Fatal(err)
	}
	for _, sid := range []string{"current-session", "other-session"} {
		if err := st.CreateSession(ctx, sid, root.ID, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.(*store.DBStore).DB().ExecContext(ctx,
		`CREATE TRIGGER fail_sessions_delete BEFORE DELETE ON sessions BEGIN SELECT RAISE(ABORT, 'forced failure'); END`); err != nil {
		t.Fatalf("trigger: %v", err)
	}
	tok := "profile-csrf-token"
	csrfCookie := &http.Cookie{Name: csrfCookieName, Value: csrfCookieValue(tok, root.ID)}
	current := &http.Cookie{Name: sessionCookie, Value: "current-session"}
	w := doWithCookies(t, srv, http.MethodPost, "/settings/profile/password", url.Values{
		"old_password":     {"password"},
		"new_password":     {"new-password-123"},
		"confirm_password": {"new-password-123"},
	}, map[string]string{csrfHeaderName: tok}, csrfCookie, current)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("password change: %d", w.Code)
	}
	u, err := st.GetUserByID(ctx, root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := auth.VerifyPassword("password", u.PasswordHash); err != nil || !ok {
		t.Fatal("старый пароль должен остаться при ошибке отзыва сессий")
	}
	if _, err := st.GetSessionUser(ctx, "other-session"); err != nil {
		t.Fatalf("сессии должны остаться после отката: %v", err)
	}
}
