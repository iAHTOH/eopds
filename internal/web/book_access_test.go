package web

import (
	"testing"

	"github.com/iAHTOH/eopds/internal/store"
)

// Изъятые книги остаются видимыми в каталоге, но выдача файла проверяет права.
func TestMayDownloadBook(t *testing.T) {
	reader := &store.User{ID: 2, Username: "reader", Role: "reader"}
	readerAllowed := &store.User{ID: 3, Username: "vip", Role: "reader", AllowAdult: true}
	moderator := &store.User{ID: 4, Username: "mod", Role: "moderator"}
	admin := &store.User{ID: 1, Username: "admin", Role: "admin", IsRoot: true}

	normal := store.LibraryBook{ID: 10, Title: "Обычная"}
	restricted := store.LibraryBook{ID: 11, Title: "Изъятая", Restricted: true}

	cases := []struct {
		name string
		user *store.User
		book store.LibraryBook
		want bool
	}{
		{"гость + обычная", nil, normal, false},
		{"гость + ограниченная", nil, restricted, false},
		{"читатель + обычная", reader, normal, true},
		{"читатель + ограниченная", reader, restricted, false},
		{"читатель с правом + ограниченная", readerAllowed, restricted, true},
		{"читатель с правом + обычная", readerAllowed, normal, true},
		{"модератор + ограниченная", moderator, restricted, true},
		{"админ + ограниченная", admin, restricted, true},
	}
	for _, c := range cases {
		if got := mayDownloadBook(c.user, c.book); got != c.want {
			t.Errorf("%s: mayDownloadBook = %v, want %v", c.name, got, c.want)
		}
	}
}

// Модератору нужен доступ к файлу, чтобы проверять ограниченные книги.
func TestCanOpenRestricted(t *testing.T) {
	if !canOpenRestricted(&store.User{Role: "moderator"}) {
		t.Error("модератор должен иметь доступ к ограниченным книгам")
	}
	if !canOpenRestricted(&store.User{Role: "admin"}) {
		t.Error("админ должен иметь доступ к ограниченным книгам")
	}
	if canOpenRestricted(&store.User{Role: "reader"}) {
		t.Error("обычный читатель не должен получать доступ без права")
	}
	if canOpenRestricted(nil) {
		t.Error("гость не должен получать доступ")
	}
}
