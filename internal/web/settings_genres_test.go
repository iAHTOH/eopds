package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/store"
)

func TestModeratorBookGenreEditor(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := t.Context()
	mod, err := st.CreateManagedUser(ctx, "genre-mod", "", "hash", "moderator", false)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := st.CreateManagedUser(ctx, "genre-reader", "", "hash", "reader", false)
	if err != nil {
		t.Fatal(err)
	}
	request := func(userID int64, method, path string, form url.Values) (int, string) {
		t.Helper()
		session, err := newSessionID()
		if err != nil {
			t.Fatal(err)
		}
		if err := st.CreateSession(ctx, session, userID, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		const csrf = "genre-test-csrf"
		w := doWithCookies(t, srv, method, path, form, map[string]string{csrfHeaderName: csrf},
			&http.Cookie{Name: sessionCookie, Value: session},
			&http.Cookie{Name: csrfCookieName, Value: csrfCookieValue(csrf, userID)})
		return w.Code, w.Body.String()
	}
	_, menu := request(mod, http.MethodGet, "/settings?sec=genres", nil)
	if !strings.Contains(menu, `action="/settings/genres"`) {
		t.Fatal("moderator cannot see genre settings")
	}
	if status, _ := request(mod, http.MethodPost, "/settings/genres", url.Values{
		"code": {"local_genre"}, "group": {"sf"}, "title_ru": {"Жанр редактора"}, "title_en": {"Editor's genre"},
	}); status != http.StatusSeeOther {
		t.Fatalf("creating genre: %d", status)
	}
	input := store.IngestBook{RelPath: ".", Filename: "test.fb2", Title: "Editable", Format: "fb2"}
	book, err := st.ImportBook(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	path := "/library/book/" + strconv.FormatInt(book.BookID, 10)
	_, card := request(mod, http.MethodGet, path, nil)
	if !strings.Contains(card, `edit_genres=1#genres`) {
		t.Fatal("moderator cannot open the genre editor from the card")
	}
	_, editor := request(mod, http.MethodGet, path+"?edit_genres=1", nil)
	if !strings.Contains(editor, `name="genre" multiple`) || !strings.Contains(editor, "Editor&#39;s genre") {
		t.Fatal("editor is missing the custom dictionary genre")
	}
	_, card = request(reader, http.MethodGet, path+"?edit_genres=1", nil)
	if strings.Contains(card, `edit_genres=1#genres`) || strings.Contains(card, `name="genre" multiple`) {
		t.Fatal("reader can see staff editing controls")
	}
	groups, err := st.GenreCatalogue(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, group := range groups {
		for _, g := range group.Genres {
			if g.Code == "local_genre" || g.Code == "humor" {
				ids = append(ids, strconv.FormatInt(g.ID, 10))
			}
		}
	}
	form := url.Values{"genre": ids}
	if status, _ := request(reader, http.MethodPost, path+"/genres", form); status != http.StatusForbidden {
		t.Fatalf("reader write: %d", status)
	}
	if status, _ := request(mod, http.MethodPost, path+"/genres", form); status != http.StatusSeeOther {
		t.Fatalf("moderator write: %d", status)
	}
	input.Genres = []string{"sf_social"}
	if _, err := st.ImportBook(ctx, input); err != nil {
		t.Fatal(err)
	}
	saved, err := st.GetBook(ctx, book.BookID)
	if err != nil || len(saved.Genres) != 2 || saved.Genres[0].Code != "humor" || saved.Genres[1].Code != "local_genre" {
		t.Fatalf("manual genre assignment was lost on rescan: %v, %v", saved.Genres, err)
	}
}
