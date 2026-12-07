package web

import (
	"net/http"

	"github.com/iAHTOH/eopds/internal/store"
)

// canOpenRestricted решает, разрешено ли пользователю открыть файл книги
// с ограниченным доступом (books.restricted <> 0).
//
// Ограниченные книги — те, что изъяты из публичного каталога (в индексе
// Flibusta помечены DEL=1). Их карточка видна всем, но файл выдаётся только
// тем, кому это разрешено.
//
// Правила:
//   - модератор и администратор — всегда: иначе нельзя управлять каталогом;
//   - остальным — по праву users.allow_adult (в интерфейсе «Ограниченный
//     доступ», исторически флаг назывался «18+»);
//   - неавторизованным — нельзя (доступ к файлам требует входа).
func canOpenRestricted(u *store.User) bool {
	if u == nil {
		return false
	}
	if rank(u.Role, u.IsRoot) >= 2 { // moderator и выше
		return true
	}
	return u.AllowAdult
}

// mayDownloadBook проверяет, может ли пользователь получить файл книги.
// Обычная книга доступна всем авторизованным; ограниченная — по правилам
// canOpenRestricted.
func mayDownloadBook(u *store.User, book store.LibraryBook) bool {
	if !book.Restricted {
		return u != nil
	}
	return canOpenRestricted(u)
}

// denyRestrictedBooks отвечает отказом на попытку получить файл ограниченной
// книги. Код 403 с пояснением: это не «не найдено», а именно запрет.
func (s *Server) denyRestrictedBooks(w http.ResponseWriter, r *http.Request) {
	http.Error(w, s.tr(r)("lib.restricted_denied"), http.StatusForbidden)
}
