package web

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"strings"
)

// CSRF использует double-submit cookie для гостевых форм и для вошедших пользователей.
// На изменяющих запросах _csrf или X-CSRF-Token сверяется с cookie за постоянное время.
// Cookie привязана к ID пользователя, поэтому токен вкладки недействителен после смены аккаунта.

const (
	csrfCookieName = "eopds_csrf"
	csrfHeaderName = "X-CSRF-Token"
	csrfFormField  = "_csrf"
)

// csrfTokenBytes — длина случайного токена (32 байта → 43 символа base64url).
const csrfTokenBytes = 32

func newCSRFToken() (string, error) {
	b := make([]byte, csrfTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// csrfCookieValue формирует «пломбу» cookie: токен + привязка к пользователю.
// userID = 0 — гостевая форма (привязки нет).
func csrfCookieValue(token string, userID int64) string {
	if userID == 0 {
		return token + ".g"
	}
	sum := sha256.Sum256([]byte("csrf|" + token + "|" + itoa64(userID)))
	return token + ".u" + base64.RawURLEncoding.EncodeToString(sum[:12])
}

func csrfTokenFromCookie(v string) string {
	if i := strings.LastIndexByte(v, '.'); i > 0 {
		return v[:i]
	}
	return ""
}

// csrfCookieValid проверяет, что cookie выдана этому пользователю.
func csrfCookieValid(cookieVal, token string, userID int64) bool {
	return subtle.ConstantTimeCompare([]byte(cookieVal), []byte(csrfCookieValue(token, userID))) == 1
}

func csrfToken(r *http.Request) string {
	if v, ok := r.Context().Value(csrfCtxKey).(string); ok {
		return v
	}
	return ""
}

// setCSRFCookie выдаёт токен, если его нет или он относится к другому пользователю.
func (s *Server) setCSRFCookie(w http.ResponseWriter, r *http.Request) string {
	var userID int64
	if u := currentUser(r); u != nil {
		userID = u.ID
	}
	if c, err := r.Cookie(csrfCookieName); err == nil && c.Value != "" {
		if tok := csrfTokenFromCookie(c.Value); tok != "" && csrfCookieValid(c.Value, tok, userID) {
			return tok
		}
	}
	tok, err := newCSRFToken()
	if err != nil {
		s.log.Error("csrf: токен", "err", err)
		return ""
	}
	s.writeCSRFCookie(w, r, tok, userID)
	return tok
}

func (s *Server) writeCSRFCookie(w http.ResponseWriter, r *http.Request, token string, userID int64) {
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookieName,
		Value:    csrfCookieValue(token, userID),
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		// Cookie сессионная: живёт, пока открыт браузер; токен для fetch
		// берётся со страницы, а не из JS-доступа к cookie.
	})
}

// isHTTPS определяет, пришёл ли запрос по HTTPS (с учётом прокси).
func isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	p := r.Header.Get("X-Forwarded-Proto")
	if i := strings.IndexByte(p, ','); i >= 0 {
		p = p[:i]
	}
	return strings.EqualFold(strings.TrimSpace(p), "https")
}

func csrfExempt(r *http.Request) bool {
	// Мастер установки: пользователей ещё нет, токен негде взять.
	if r.Method == http.MethodPost && r.URL.Path == "/install" {
		return true
	}
	return false
}

func hasBasicAuth(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("Authorization"), "Basic ")
}

// checkCSRF сверяет токен из запроса с cookie.
func (s *Server) checkCSRF(r *http.Request) bool {
	c, err := r.Cookie(csrfCookieName)
	if err != nil || c.Value == "" {
		return false
	}
	tok := csrfTokenFromCookie(c.Value)
	sent := r.Header.Get(csrfHeaderName)
	if sent == "" {
		// Формы с enctype=multipart/form-data (например, загрузка аватарки)
		// ParseForm НЕ разбирает — нужен ParseMultipartForm. Для обычных
		// urlencoded-форм ParseForm достаточно. Лимит тела — как у загрузки
		// аватара (4 МиБ), чтобы не буферизовать лишнее.
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
			_ = r.ParseMultipartForm(8 << 20)
			sent = r.FormValue(csrfFormField)
		} else {
			_ = r.ParseForm()
			sent = r.PostFormValue(csrfFormField)
		}
	}
	if tok == "" || sent == "" {
		return false
	}
	if subtle.ConstantTimeCompare([]byte(tok), []byte(sent)) != 1 {
		return false
	}
	var userID int64
	if u := currentUser(r); u != nil {
		userID = u.ID
	}
	return csrfCookieValid(c.Value, tok, userID)
}

// csrfFailed отдаёт 403 и сообщает об отказе в лог.
func (s *Server) csrfFailed(w http.ResponseWriter, r *http.Request) {
	s.log.Warn("csrf: токен не совпал", "method", r.Method, "path", r.URL.Path,
		"remote", clientIP(r))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write([]byte("CSRF token missing or invalid. Reload the page and try again.\n"))
}
