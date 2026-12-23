package web

import "github.com/iAHTOH/eopds/internal/store"

type NavItem struct {
	Sec   string // значение ?sec=
	Label string // ключ i18n подписи
}

type NavGroup struct {
	Title string // ключ i18n заголовка группы
	Items []NavItem
}

// rank — числовой вес роли (больше — выше).
func rank(role string, isRoot bool) int {
	if isRoot || role == "admin" {
		return 3
	}
	if role == "moderator" {
		return 2
	}
	return 1
}

// settingsNav строит меню по роли и скрывает системные разделы в деморежиме.
func settingsNav(u *store.User, demoMode bool) []NavGroup {
	if u == nil {
		return nil
	}
	r := rank(u.Role, u.IsRoot)

	var groups []NavGroup

	// Пользователи (модератор и админ).
	var users []NavItem
	if r >= 2 {
		users = append(users, NavItem{Sec: "users", Label: "settings.nav_users"})
	}
	if r >= 2 {
		users = append(users, NavItem{Sec: "requests", Label: "settings.nav_requests"})
	}
	if r >= 3 && !demoMode {
		users = append(users, NavItem{Sec: "invites", Label: "settings.nav_invites"})
	}
	if len(users) > 0 {
		groups = append(groups, NavGroup{Title: "settings.group_users", Items: users})
	}

	// Сканирование доступно админам, справочник жанров — и модераторам.
	var library []NavItem
	if r >= 3 && !demoMode {
		library = append(library, NavItem{Sec: "scan", Label: "settings.nav_scan"})
	}
	if r >= 2 {
		library = append(library, NavItem{Sec: "genres", Label: "cat.genres"})
		groups = append(groups, NavGroup{
			Title: "settings.group_library",
			Items: library,
		})
	}

	// Система (только админ).
	if r >= 3 && !demoMode {
		groups = append(groups, NavGroup{
			Title: "settings.group_system",
			Items: []NavItem{
				{Sec: "general", Label: "settings.nav_general"},
				{Sec: "mail", Label: "settings.nav_mail"},
				{Sec: "telegram", Label: "settings.nav_telegram"},
				{Sec: "whatsapp", Label: "settings.nav_whatsapp"},
				{Sec: "speech", Label: "settings.nav_speech"},
				{Sec: "log", Label: "settings.nav_log"},
			},
		})
	}

	// Обслуживание (только админ) — в самом конце.
	if r >= 3 && !demoMode {
		groups = append(groups, NavGroup{
			Title: "settings.group_maint",
			Items: []NavItem{
				{Sec: "updates", Label: "settings.nav_updates"},
				{Sec: "backup", Label: "settings.nav_backup"},
			},
		})
	}

	return groups
}
