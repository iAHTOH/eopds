package web

import (
	"net/http"
	"time"

	"github.com/iAHTOH/eopds/internal/platform/i18n"
	"github.com/iAHTOH/eopds/internal/store"
)

const userStatsLimit = 100

// canViewUserStats — персональную активность видят модератор и администратор
// для тех пользователей, которыми они вправе управлять (как и кнопку
// «Сбросить пароль»). Модератор видит статистику читателей, администратор —
// читателей и модераторов.
func canViewUserStats(actor, target *store.User) bool {
	if actor == nil || target == nil || !canViewEvents(actor) {
		return false
	}
	return canManageUser(actor, target)
}

// handleUserStats — GET /settings/users/{id}/stats: HTML-фрагмент журнала
// активности пользователя для раскрывающейся панели в «Настройки → Пользователи».
func (s *Server) handleUserStats(w http.ResponseWriter, r *http.Request) {
	actor := currentUser(r)
	target, ok := s.loadUserParam(w, r)
	if !ok {
		return
	}
	if !canViewUserStats(actor, target) {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	st := s.getStore()
	if st == nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	evs, err := st.SystemEventsByActor(r.Context(), target.Username, userStatsLimit)
	if err != nil {
		s.log.Warn("users: статистика активности", "user", target.Username, "err", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	lang := resolveLang(r)
	if !s.i18n.Has(lang) {
		lang = i18n.DefaultLang
	}
	tmpl, ok := s.pages["settings/"+lang]
	if !ok {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	data := map[string]any{
		"Events": eventViews(evs, s.translatorFor(r), time.Local),
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := tmpl.ExecuteTemplate(w, "user_activity_rows", data); err != nil {
		s.log.Error("users: рендер статистики", "user", target.Username, "err", err)
	}
}
