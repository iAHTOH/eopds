package store

import (
	"context"
	"testing"
	"time"
)

func createTestSessions(t *testing.T, st Store, userID int64, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if err := st.CreateSession(context.Background(), id, userID, time.Now().Add(time.Hour)); err != nil {
			t.Fatalf("create session %q: %v", id, err)
		}
	}
}

func TestSetUserPasswordManagedAtomicSessions(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if _, err := st.CreateRootAdmin(ctx, "root", "h", ""); err != nil {
		t.Fatal(err)
	}
	uid, err := st.CreateManagedUser(ctx, "reader1", "", "oldhash", "reader", false)
	if err != nil {
		t.Fatal(err)
	}
	createTestSessions(t, st, uid, "keep", "other")

	if err := st.SetUserPasswordManaged(ctx, uid, "newhash", true, "keep"); err != nil {
		t.Fatalf("SetUserPasswordManaged: %v", err)
	}
	u, err := st.GetUserByID(ctx, uid)
	if err != nil || u.PasswordHash != "newhash" || !u.MustChangePassword {
		t.Fatalf("user = %+v, err=%v", u, err)
	}
	if _, err := st.GetSessionUser(ctx, "keep"); err != nil {
		t.Fatalf("текущая сессия должна остаться: %v", err)
	}
	if _, err := st.GetSessionUser(ctx, "other"); err == nil {
		t.Fatal("остальные сессии должны быть отозваны")
	}
}

func TestSetUserPasswordManagedRollbackOnSessionDeleteError(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if _, err := st.CreateRootAdmin(ctx, "root", "h", ""); err != nil {
		t.Fatal(err)
	}
	uid, err := st.CreateManagedUser(ctx, "reader1", "", "hash1", "reader", false)
	if err != nil {
		t.Fatal(err)
	}
	createTestSessions(t, st, uid, "s1")
	if _, err := st.(*DBStore).db.ExecContext(ctx,
		`CREATE TRIGGER fail_sessions_delete BEFORE DELETE ON sessions BEGIN SELECT RAISE(ABORT, 'forced failure'); END`); err != nil {
		t.Fatalf("trigger: %v", err)
	}
	if err := st.SetUserPasswordManaged(ctx, uid, "hash2", true, ""); err == nil {
		t.Fatal("ожидалась ошибка удаления сессий")
	}
	u, err := st.GetUserByID(ctx, uid)
	if err != nil || u.PasswordHash != "hash1" || u.MustChangePassword {
		t.Fatalf("пароль должен откатиться: %+v, err=%v", u, err)
	}
	if _, err := st.GetSessionUser(ctx, "s1"); err != nil {
		t.Fatalf("сессии должны остаться после отката: %v", err)
	}
}

func TestSetUserPasswordAndRevokeSessionsAtomic(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	rootID, err := st.CreateRootAdmin(ctx, "root", "oldhash", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.(*DBStore).db.ExecContext(ctx,
		"UPDATE users SET must_change_password = 1 WHERE id = ?", rootID); err != nil {
		t.Fatal(err)
	}
	createTestSessions(t, st, rootID, "current", "other")

	if err := st.SetUserPasswordAndRevokeSessions(ctx, rootID, "newhash", "current"); err != nil {
		t.Fatalf("SetUserPasswordAndRevokeSessions: %v", err)
	}
	u, err := st.GetUserByID(ctx, rootID)
	if err != nil || u.PasswordHash != "newhash" || u.MustChangePassword {
		t.Fatalf("root user = %+v, err=%v", u, err)
	}
	if _, err := st.GetSessionUser(ctx, "current"); err != nil {
		t.Fatalf("текущая сессия должна остаться: %v", err)
	}
	if _, err := st.GetSessionUser(ctx, "other"); err == nil {
		t.Fatal("остальные сессии должны быть отозваны")
	}

	// Ошибка удаления сессий откатывает и смену пароля.
	createTestSessions(t, st, rootID, "extra")
	if _, err := st.(*DBStore).db.ExecContext(ctx,
		`CREATE TRIGGER fail_sessions_delete BEFORE DELETE ON sessions BEGIN SELECT RAISE(ABORT, 'forced failure'); END`); err != nil {
		t.Fatalf("trigger: %v", err)
	}
	if err := st.SetUserPasswordAndRevokeSessions(ctx, rootID, "hash3", "current"); err == nil {
		t.Fatal("ожидалась ошибка удаления сессий")
	}
	u, _ = st.GetUserByID(ctx, rootID)
	if u.PasswordHash != "newhash" {
		t.Fatalf("пароль должен откатиться, получено %q", u.PasswordHash)
	}
}
