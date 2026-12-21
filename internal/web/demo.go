package web

import (
	"net/http"
	"strings"

	"github.com/iAHTOH/eopds/internal/store"
)

func demoAccount(name string) bool {
	return name == "admin" || name == "moderator" || name == "reader"
}

func (s *Server) protectedDemoUser(u *store.User) bool {
	return s.cfg.DemoMode && u != nil && demoAccount(u.Username)
}

// ReplaceDemoStore switches the active catalogue after in-flight requests
// finish. The caller owns the old database and can close it after the switch.
func (s *Server) ReplaceDemoStore(next store.Store) {
	s.demoRequests.Lock()
	defer s.demoRequests.Unlock()
	s.SetStore(next)
}

func (s *Server) demoGuard(mux *http.ServeMux, next http.Handler) http.Handler {
	if !s.cfg.DemoMode {
		return next
	}
	busy := make(chan struct{}, 20)
	expensive := make(chan struct{}, 2)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'; form-action 'self'; base-uri 'self'; object-src 'none'")
		_, route := mux.Handler(r)
		if !demoRouteAllowed(r.Method, route) {
			http.Error(w, s.tr(r)("demo.unavailable"), http.StatusForbidden)
			return
		}
		select {
		case busy <- struct{}{}:
			defer func() { <-busy }()
		default:
			w.Header().Set("Retry-After", "3")
			http.Error(w, s.tr(r)("demo.busy"), http.StatusTooManyRequests)
			return
		}
		format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("fmt")))
		if route == "GET /library/book/{id}/html" ||
			route == "GET /library/book/{id}/reader/pages" ||
			route == "GET /library/book/{id}/reader/page/{page}" ||
			route == "GET /library/book/{id}/download" &&
				(format == "zip" || format == "fb2+zip" || strings.HasPrefix(format, "epub") || format == "kepub") {
			select {
			case expensive <- struct{}{}:
				defer func() { <-expensive }()
			default:
				w.Header().Set("Retry-After", "3")
				http.Error(w, s.tr(r)("demo.busy"), http.StatusTooManyRequests)
				return
			}
		}
		if r.ContentLength > 64<<10 {
			http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		s.demoRequests.RLock()
		defer s.demoRequests.RUnlock()
		next.ServeHTTP(w, r)
	})
}

func demoRouteAllowed(method, route string) bool {
	if method == http.MethodGet || method == http.MethodHead {
		switch route {
		case "GET /install", "GET /reset", "GET /reset/confirm", "GET /verify", "GET /invite",
			"GET /settings/whatsapp/qr", "GET /settings/whatsapp/status",
			"GET /settings/update", "GET /api/admin/update", "GET /dashboard/events/download":
			return false
		default:
			return true
		}
	}
	// A new route that changes state needs an explicit demo policy.
	switch route {
	case "POST /login", "POST /logout",
		"POST /library/book/{id}/progress", "POST /library/book/{id}/rate",
		"POST /library/book/{id}/comment", "POST /library/book/{id}/comment/{cid}/delete",
		"POST /library/shelf/{id}/remove",
		"POST /settings/genres", "POST /library/book/{id}/genres",
		"POST /settings/users/create", "POST /settings/users/{id}/role",
		"POST /settings/users/{id}/active", "POST /settings/users/{id}/password",
		"POST /settings/users/{id}/delete",
		"POST /settings/profile", "POST /settings/profile/opds",
		"POST /settings/profile/password", "POST /settings/profile/logout-others",
		"POST /messages/new", "POST /messages/{id}/send", "POST /messages/{id}/read",
		"POST /messages/{id}/hide", "POST /messages/{id}/mute":
		return true
	default:
		return false
	}
}
