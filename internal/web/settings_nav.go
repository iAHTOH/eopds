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
	if r >= 2 {
		groups = append(groups, NavGroup{
			Items: []NavItem{{Sec: "users", Label: "settings.nav_users"}},
		})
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

	// Модератору доступен только просмотр журнала, настройки меняет администратор.
	if canViewEvents(u) && !demoMode {
		system := NavGroup{Title: "settings.group_system"}
		if r >= 3 {
			system.Items = []NavItem{
				{Sec: "general", Label: "settings.nav_general"},
				{Sec: "mail", Label: "settings.nav_mail"},
				{Sec: "telegram", Label: "settings.nav_telegram"},
				{Sec: "whatsapp", Label: "settings.nav_whatsapp"},
				{Sec: "speech", Label: "settings.nav_speech"},
			}
		}
		system.Items = append(system.Items, NavItem{Sec: "log", Label: "settings.nav_log"})
		groups = append(groups, system)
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
