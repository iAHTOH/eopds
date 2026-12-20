package web

import (
	"crypto/rand"
	"errors"
	"math/big"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/iAHTOH/eopds/internal/account/auth"
	"github.com/iAHTOH/eopds/internal/store"
)

// Управление пользователями (раздел /settings?sec=users).
//
// Матрица прав (см. canManageUser):
//   - admin/root — управляет всеми, кроме root и себя (понижение/деактивация/
//     удаление); роли меняет только admin.
//   - moderator — управляет только читателями (создаёт/приглашает читателей,
//     деактивирует, сбрасывает пароль); роли менять и удалять не может,
//     других модераторов/админов не трогает.
//   - reader — раздел недоступен.

// Роли, которыми может управлять модератор (только читатели).
const roleReader = "reader"

var usernameRe = regexp.MustCompile(`^[A-Za-z0-9_.\-]{3,32}$`)

// userRowView — строка таблицы пользователей с предвычисленными правами
// текущего актора (набор действий для кнопок в интерфейсе).
type userRowView struct {
	User      *store.User
	CanManage bool // деактивация/сброс пароля
	CanRole   bool // смена роли
	CanDelete bool // удаление
}

// canManageUser сообщает, может ли actor управлять учётной записью target
// (деактивация, смена пароля). Возвращает false для root и для себя.
func canManageUser(actor, target *store.User) bool {
	if actor == nil || target == nil {
		return false
	}
	if target.IsRoot {
		return false
	}
	if actor.ID == target.ID {
		return false // себя не деактивируем/не удаляем/не сбрасываем
	}
	// Нельзя управлять пользователем с рангом выше своего.
	if rank(target.Role, target.IsRoot) >= rank(actor.Role, actor.IsRoot) {
		return false
	}
	return true
}

// canChangeRole — смену роли может только admin, и только не у root/себя.
func canChangeRole(actor, target *store.User) bool {
	return rank(actor.Role, actor.IsRoot) >= 3 && canManageUser(actor, target)
}

// canDelete — удалять может только admin, не root и не себя.
func canDelete(actor, target *store.User) bool {
	return rank(actor.Role, actor.IsRoot) >= 3 && canManageUser(actor, target)
}

// assignableRole проверяет, может ли actor выдать роль role новому пользователю
// (или сменить на неё).
//
// Администратор в системе ровно один — единственный root, созданный при
// инсталляции. Поэтому роль admin через интерфейс не выдаётся никому:
//   - moderator — только reader;
//   - admin/root  — reader и moderator (но не admin).
func assignableRole(actor *store.User, role string) bool {
	switch role {
	case "moderator", "reader":
	default:
		// "admin" и любые неизвестные значения — запрещены.
		return false
	}
	if actor == nil {
		return false
	}
	// Выдавать роли вправе только модератор и выше.
	if rank(actor.Role, actor.IsRoot) < 2 {
		return false
	}
	if rank(actor.Role, actor.IsRoot) >= 3 {
		return true
	}
	// Модератор — только читателей.
	return role == roleReader
}

// loadUserParam достаёт target-пользователя по {id} из пути.
func (s *Server) loadUserParam(w http.ResponseWriter, r *http.Request) (*store.User, bool) {
	st := s.getStore()
	if st == nil {
		http.Redirect(w, r, "/settings?sec=users", http.StatusSeeOther)
		return nil, false
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return nil, false
	}
	target, err := st.GetUserByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return nil, false
		}
		s.log.Error("users: load target", "err", err)
		http.Error(w, "load failed", http.StatusInternalServerError)
		return nil, false
	}
	if s.protectedDemoUser(target) {
		http.Error(w, s.tr(r)("demo.protected_account"), http.StatusForbidden)
		return nil, false
	}
	return target, true
}

// usersRedirect ведёт обратно в раздел «Пользователи» с кодом результата.
func (s *Server) usersRedirect(w http.ResponseWriter, r *http.Request, flash string) {
	url := "/settings?sec=users&lang=" + resolveLang(r)
	if flash != "" {
		url += "&users_flash=" + flash
	}
	http.Redirect(w, r, url, http.StatusSeeOther)
}

// handleUserCreate создаёт пользователя с логином и (сгенерированным) паролем.
// Модератор может создать только читателя.
func (s *Server) handleUserCreate(w http.ResponseWriter, r *http.Request) {
	actor := currentUser(r)
	if actor == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	_ = r.ParseForm()
	st := s.getStore()
	if st == nil {
		http.Error(w, "no store", http.StatusInternalServerError)
		return
	}

	username := strings.TrimSpace(r.PostFormValue("username"))
	email := strings.TrimSpace(r.PostFormValue("email"))
	if s.cfg.DemoMode {
		email = ""
	}
	role := r.PostFormValue("role")
	if role == "" {
		role = roleReader
	}

	if !usernameRe.MatchString(username) {
		s.log.Warn("users: недопустимый логин", "user", username)
		s.usersRedirect(w, r, "bad_username")
		return
	}
	if !assignableRole(actor, role) {
		s.log.Warn("users: роль недоступна для выдачи", "actor", actor.Username, "role", role)
		s.usersRedirect(w, r, "forbidden")
		return
	}

	password, err := generatePassword()
	if err != nil {
		s.log.Error("users: generate password", "err", err)
		s.usersRedirect(w, r, "error")
		return
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		s.log.Error("users: hash password", "err", err)
		s.usersRedirect(w, r, "error")
		return
	}

	if _, err := st.CreateManagedUser(r.Context(), username, email, hash, role, true); err != nil {
		s.log.Warn("users: create", "err", err)
		s.usersRedirect(w, r, "exists")
		return
	}

	s.log.Info("пользователь создан", "by", actor.Username, "user", username, "role", role)
	s.logEventUser(r.Context(), actor, store.EventInfo, "user.create", map[string]string{
		"user": username, "role": role,
	})
	s.renderUserPasswordOnce(w, r, password, username)
}

// renderUserPasswordOnce показывает сгенерированный пароль один раз.
func (s *Server) renderUserPasswordOnce(w http.ResponseWriter, r *http.Request, password, username string) {
	data := s.baseData(r)
	data["Nav"] = "settings"
	s.settingsData(r, data)
	data["GeneratedPassword"] = password
	data["GeneratedFor"] = username
	s.render(w, r, "settings", data)
}

// handleUserRole меняет роль пользователя (только admin).
func (s *Server) handleUserRole(w http.ResponseWriter, r *http.Request) {
	actor := currentUser(r)
	target, ok := s.loadUserParam(w, r)
	if !ok {
		return
	}
	if !canChangeRole(actor, target) {
		s.usersRedirect(w, r, "forbidden")
		return
	}
	_ = r.ParseForm()
	role := r.PostFormValue("role")
	if !assignableRole(actor, role) {
		s.usersRedirect(w, r, "forbidden")
		return
	}
	st := s.getStore()
	if err := st.SetUserRole(r.Context(), target.ID, role); err != nil {
		s.log.Error("users: set role", "err", err)
		s.usersRedirect(w, r, "error")
		return
	}
	s.logEventUser(r.Context(), actor, store.EventInfo, "user.role", map[string]string{
		"user": target.Username, "role": role,
	})
	s.usersRedirect(w, r, "role_ok")
}

// handleUserActive включает/выключает пользователя.
func (s *Server) handleUserActive(w http.ResponseWriter, r *http.Request) {
	actor := currentUser(r)
	target, ok := s.loadUserParam(w, r)
	if !ok {
		return
	}
	if !canManageUser(actor, target) {
		s.usersRedirect(w, r, "forbidden")
		return
	}
	_ = r.ParseForm()
	active := r.PostFormValue("active") == "1"
	st := s.getStore()
	if err := st.SetUserActive(r.Context(), target.ID, active); err != nil {
		s.log.Error("users: set active", "err", err)
		s.usersRedirect(w, r, "error")
		return
	}
	s.logEventUser(r.Context(), actor, store.EventInfo, "user.active", map[string]string{
		"user": target.Username, "active": strconv.FormatBool(active),
	})
	s.usersRedirect(w, r, "active_ok")
}

// handleUserPassword сбрасывает пароль пользователя на новый сгенерированный.
func (s *Server) handleUserPassword(w http.ResponseWriter, r *http.Request) {
	actor := currentUser(r)
	target, ok := s.loadUserParam(w, r)
	if !ok {
		return
	}
	if !canManageUser(actor, target) {
		s.usersRedirect(w, r, "forbidden")
		return
	}
	password, err := generatePassword()
	if err != nil {
		s.usersRedirect(w, r, "error")
		return
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		s.usersRedirect(w, r, "error")
		return
	}
	st := s.getStore()
	// Отзываем все сессии пользователя; must_change — требуем смену при входе.
	if err := st.SetUserPasswordManaged(r.Context(), target.ID, hash, true, ""); err != nil {
		s.log.Error("users: set password", "err", err)
		s.usersRedirect(w, r, "error")
		return
	}
	s.logEventUser(r.Context(), actor, store.EventWarn, "user.password", map[string]string{
		"user": target.Username,
	})
	s.renderUserPasswordOnce(w, r, password, target.Username)
}

// handleUserDelete удаляет пользователя (только admin).
func (s *Server) handleUserDelete(w http.ResponseWriter, r *http.Request) {
	actor := currentUser(r)
	target, ok := s.loadUserParam(w, r)
	if !ok {
		return
	}
	if !canDelete(actor, target) {
		s.usersRedirect(w, r, "forbidden")
		return
	}
	_ = r.ParseForm()
	if r.PostFormValue("confirm") != "yes" {
		s.usersRedirect(w, r, "")
		return
	}
	st := s.getStore()
	if err := st.DeleteUser(r.Context(), target.ID); err != nil {
		s.log.Error("users: delete", "err", err)
		s.usersRedirect(w, r, "error")
		return
	}
	s.logEventUser(r.Context(), actor, store.EventWarn, "user.delete", map[string]string{
		"user": target.Username,
	})
	s.usersRedirect(w, r, "delete_ok")
}

// generatePassword генерирует читаемый криптостойкий пароль (≥12 символов)
// без визуально похожих символов (0/O, 1/l/I).
func generatePassword() (string, error) {
	const (
		lower  = "abcdefghjkmnpqrstuvwxyz"  // без i, l, o
		upper  = "ABCDEFGHJKLMNPQRSTUVWXYZ" // без I, O
		digit  = "23456789"                 // без 0, 1
		alpha  = lower + upper + digit
		length = 14
	)
	b := make([]byte, length)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alpha))))
		if err != nil {
			return "", err
		}
		b[i] = alpha[n.Int64()]
	}
	return string(b), nil
}
