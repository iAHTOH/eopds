package web

import (
	"testing"

	"github.com/iAHTOH/eopds/internal/store"
)

// TestUserPermissionMatrix проверяет матрицу прав управления пользователями.
func TestUserPermissionMatrix(t *testing.T) {
	root := &store.User{ID: 1, Username: "root", Role: "admin", IsRoot: true}
	admin := &store.User{ID: 2, Username: "admin", Role: "admin"}
	mod := &store.User{ID: 3, Username: "mod", Role: "moderator"}
	reader := &store.User{ID: 4, Username: "reader", Role: "reader"}
	otherMod := &store.User{ID: 5, Username: "mod2", Role: "moderator"}

	cases := []struct {
		name      string
		actor     *store.User
		target    *store.User
		canManage bool
		canRole   bool
		canDelete bool
	}{
		// Admin управляет читателями/модераторами.
		{"admin→reader", admin, reader, true, true, true},
		{"admin→mod", admin, mod, true, true, true},
		// admin не управляет root.
		{"admin→root", admin, root, false, false, false},
		// admin не управляет собой.
		{"admin→admin(self)", admin, admin, false, false, false},
		// Модератор управляет только читателями.
		{"mod→reader", mod, reader, true, false, false},
		// Модератор не управляет другим модератором, админом, root.
		{"mod→mod", mod, otherMod, false, false, false},
		{"mod→admin", mod, admin, false, false, false},
		{"mod→root", mod, root, false, false, false},
		{"mod→self", mod, mod, false, false, false},
		// Читатель ничего не управляет.
		{"reader→mod", reader, mod, false, false, false},
		{"reader→self", reader, reader, false, false, false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := canManageUser(c.actor, c.target); got != c.canManage {
				t.Errorf("canManageUser = %v, want %v", got, c.canManage)
			}
			if got := canChangeRole(c.actor, c.target); got != c.canRole {
				t.Errorf("canChangeRole = %v, want %v", got, c.canRole)
			}
			if got := canDelete(c.actor, c.target); got != c.canDelete {
				t.Errorf("canDelete = %v, want %v", got, c.canDelete)
			}
		})
	}
}

// TestAssignableRole проверяет, какие роли актор вправе выдать.
func TestAssignableRole(t *testing.T) {
	admin := &store.User{Role: "admin"}
	mod := &store.User{Role: "moderator"}
	reader := &store.User{Role: "reader"}

	if !assignableRole(admin, "moderator") || !assignableRole(admin, "reader") {
		t.Errorf("admin вправе выдавать moderator/reader")
	}
	// Администратор в системе ровно один (root) — роль admin не выдаётся.
	if assignableRole(admin, "admin") {
		t.Errorf("роль admin не должна быть назначаемой: админ может быть только один")
	}
	// root (is_root=true) — тот же запрет: второго админа не появляется.
	rootUser := &store.User{Role: "admin", IsRoot: true}
	if assignableRole(rootUser, "admin") {
		t.Errorf("даже root не может назначить роль admin другому пользователю")
	}
	if assignableRole(mod, "admin") || assignableRole(mod, "moderator") {
		t.Errorf("модератор не вправе выдавать admin/moderator")
	}
	if !assignableRole(mod, "reader") {
		t.Errorf("модератор вправе выдавать reader")
	}
	if assignableRole(reader, "reader") {
		t.Errorf("читатель не вправе выдавать роли")
	}
	if assignableRole(admin, "superuser") {
		t.Errorf("недопустимая роль должна отклоняться")
	}
}
