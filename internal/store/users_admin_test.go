package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestUsersAdminManagement проверяет операции управления пользователями:
// смену роли, активность, пароль и удаление, а также защиту root.
func TestUsersAdminManagement(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	rootID, err := st.CreateRootAdmin(ctx, "root", "h", "root@example.com")
	if err != nil {
		t.Fatalf("create root: %v", err)
	}
	uid, err := st.CreateManagedUser(ctx, "reader1", "r1@example.com", "h", "reader", true)
	if err != nil {
		t.Fatalf("create managed user: %v", err)
	}

	// must_change_password взведён.
	u, err := st.GetUserByID(ctx, uid)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if !u.MustChangePassword {
		t.Errorf("must_change_password должен быть true для управляемого пользователя")
	}

	// Смена роли.
	if err := st.SetUserRole(ctx, uid, "moderator"); err != nil {
		t.Fatalf("set role: %v", err)
	}
	u, _ = st.GetUserByID(ctx, uid)
	if u.Role != "moderator" {
		t.Errorf("role = %q, want moderator", u.Role)
	}
	// Недопустимая роль.
	if err := st.SetUserRole(ctx, uid, "superuser"); err == nil {
		t.Errorf("ожидалась ошибка для недопустимой роли")
	}
	// Root сменить роль нельзя.
	if err := st.SetUserRole(ctx, rootID, "reader"); !errors.Is(err, ErrCannotModifyRoot) {
		t.Errorf("SetUserRole(root) err = %v, want ErrCannotModifyRoot", err)
	}

	// Активность.
	if err := st.SetUserActive(ctx, uid, false); err != nil {
		t.Fatalf("set active false: %v", err)
	}
	u, _ = st.GetUserByID(ctx, uid)
	if u.IsActive {
		t.Errorf("пользователь должен быть отключён")
	}
	// Root отключить нельзя.
	if err := st.SetUserActive(ctx, rootID, false); !errors.Is(err, ErrCannotModifyRoot) {
		t.Errorf("SetUserActive(root) err = %v, want ErrCannotModifyRoot", err)
	}

	// Сброс пароля: новый хеш + must_change.
	if err := st.SetUserPasswordManaged(ctx, uid, "newhash", true, ""); err != nil {
		t.Fatalf("set password: %v", err)
	}
	u, _ = st.GetUserByID(ctx, uid)
	if u.PasswordHash != "newhash" || !u.MustChangePassword {
		t.Errorf("пароль не обновился: hash=%q must=%v", u.PasswordHash, u.MustChangePassword)
	}
	// Сброс флага принудительной смены.
	if err := st.ClearMustChangePassword(ctx, uid); err != nil {
		t.Fatalf("clear must change: %v", err)
	}
	u, _ = st.GetUserByID(ctx, uid)
	if u.MustChangePassword {
		t.Errorf("must_change_password должен быть сброшен")
	}

	// Удаление root невозможно; обычного — можно.
	if err := st.DeleteUser(ctx, rootID); !errors.Is(err, ErrCannotModifyRoot) {
		t.Errorf("DeleteUser(root) err = %v, want ErrCannotModifyRoot", err)
	}
	if err := st.DeleteUser(ctx, uid); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	if _, err := st.GetUserByID(ctx, uid); !errors.Is(err, ErrNotFound) {
		t.Errorf("пользователь должен быть удалён")
	}
}

// TestInvites проверяет создание приглашения, получение по хешу, срок жизни и
// принятие.
func TestInvites(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	id, err := st.CreateInvite(ctx, Invite{
		Email:     "inv@example.com",
		Role:      "reader",
		TokenHash: "abc123",
		ExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("create invite: %v", err)
	}
	inv, err := st.GetInviteByHash(ctx, "abc123")
	if err != nil {
		t.Fatalf("get invite: %v", err)
	}
	if inv.ID != id || inv.Email != "inv@example.com" || inv.Role != "reader" {
		t.Errorf("invite = %+v", inv)
	}

	// Неверный хеш.
	if _, err := st.GetInviteByHash(ctx, "nope"); !errors.Is(err, ErrInviteNotFound) {
		t.Errorf("GetInviteByHash(nope) err = %v, want ErrInviteNotFound", err)
	}

	// Принятие — после этого приглашение недоступно.
	if err := st.MarkInviteAccepted(ctx, id); err != nil {
		t.Fatalf("mark accepted: %v", err)
	}
	if _, err := st.GetInviteByHash(ctx, "abc123"); !errors.Is(err, ErrInviteNotFound) {
		t.Errorf("принятое приглашение должно быть недоступно: %v", err)
	}
}

// TestInviteExpired проверяет, что просроченное приглашение не выдаётся.
func TestInviteExpired(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	if _, err := st.CreateInvite(ctx, Invite{
		Email: "old@example.com", Role: "reader", TokenHash: "exp",
		ExpiresAt: time.Now().Add(-time.Minute).UnixMilli(),
	}); err != nil {
		t.Fatalf("create invite: %v", err)
	}
	if _, err := st.GetInviteByHash(ctx, "exp"); !errors.Is(err, ErrInviteNotFound) {
		t.Errorf("просроченное приглашение: err = %v, want ErrInviteNotFound", err)
	}
}
