package web

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
)

// cspNonceCtxKey — ключ контекста запроса с одноразовым номером для
// инлайновых скриптов страницы.
type cspNonceCtxKey struct{}

// cspNonce возвращает номер, выданный middleware для этого запроса.
func cspNonce(r *http.Request) string {
	if r == nil {
		return ""
	}
	if v, ok := r.Context().Value(cspNonceCtxKey{}).(string); ok {
		return v
	}
	return ""
}

// newCSPNonce — случайный номер для атрибута nonce (16 байт, base64url без
// выравнивания: только буквы, цифры, «-» и «_», поэтому html/template не
// экранирует его в разметке). Пустая строка означает «номер не выдан»:
// тогда политика обходится без nonce, и инлайновые скрипты браузер не
// выполнит.
func newCSPNonce() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// contentSecurityPolicy — политика безопасности страниц EOPDS.
//
// Скрипты: только свои файлы и инлайновые блоки с nonce (каждый помечен
// атрибутом nonce="{{.CSPNonce}}", номер свой на запрос). Обработчики
// событий в разметке не пишутся: за подтверждения, автопереходы и запасные
// картинки отвечает static/js/ui-guards.js по data-атрибутам.
//
// Стили: без nonce, но с 'unsafe-inline' — в разметке много style="..."
// (высота логотипа, размеры обложек, скрытые блоки).
//
// connect-src/img-src/media-src/frame-src допускают blob: и data: — на них
// работает читалка: главы EPUB открываются как blob-документы, картинки и
// звук книги тоже приходят как blob/data.
func contentSecurityPolicy(nonce string) string {
	script := "script-src 'self'"
	if nonce != "" {
		script += " 'nonce-" + nonce + "'"
	}
	return strings.Join([]string{
		"default-src 'self'",
		script,
		"style-src 'self' 'unsafe-inline'",
		"img-src 'self' data: blob:",
		"font-src 'self' data:",
		"media-src 'self' blob: data:",
		"connect-src 'self'",
		"frame-src 'self' blob:",
		"object-src 'none'",
		"base-uri 'self'",
		"form-action 'self'",
		"frame-ancestors 'none'",
	}, "; ")
}

// withSecurityHeaders раздаёт заголовки безопасности всем ответам (и
// страницам, и статике) и выдаёт номер для инлайновых скриптов страницы.
func (s *Server) withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nonce := newCSPNonce()
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy(nonce))
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		if nonce != "" {
			r = r.WithContext(context.WithValue(r.Context(), cspNonceCtxKey{}, nonce))
		}
		next.ServeHTTP(w, r)
	})
}

// sameOriginGuard отклоняет изменяющий запрос, который браузер сам пометил
// как пришедший с другого сайта (Origin или Referer). Это вторая линия
// после CSRF-токена: работает и там, где токена нет (мастер установки), и
// не даёт принять чужую форму, даже если токен как-то утёк.
//
// Запрос без обоих заголовков пропускается: так приходят не браузерные
// клиенты (curl, OPDS-читалки, скрипты) — амбиентных cookie браузера у них
// нет, и CSRF к ним неприменим.
func (s *Server) sameOriginGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if !sameOriginRequest(r) {
			s.log.Warn("запрос с чужого источника отклонён",
				"method", r.Method, "path", r.URL.Path,
				"origin", r.Header.Get("Origin"), "referer", r.Header.Get("Referer"),
				"host", r.Host, "remote", clientIP(r))
			http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sameOriginRequest сверяет источник изменяющего запроса с адресом, по
// которому пришёл запрос. Схема не сверяется: за HTTPS-прокси приложение
// видит обычный http, а браузер присылает https.
func sameOriginRequest(r *http.Request) bool {
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		return sameOriginHost(origin, r)
	}
	if ref := strings.TrimSpace(r.Header.Get("Referer")); ref != "" {
		return sameOriginHost(ref, r)
	}
	return true
}

// sameOriginHost сравнивает хост из адреса (Origin/Referer) с хостом
// запроса. X-Forwarded-Host учитывается: прокси, переписывающий Host на
// внутренний адрес, иначе отклонял бы все формы.
func sameOriginHost(rawURL string, r *http.Request) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	for _, h := range strings.Split(r.Header.Get("X-Forwarded-Host"), ",") {
		if h = strings.TrimSpace(h); h != "" && strings.EqualFold(u.Host, h) {
			return true
		}
	}
	return false
}
