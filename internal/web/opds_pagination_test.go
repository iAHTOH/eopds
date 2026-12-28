package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/service/discovery/opds"
	"github.com/iAHTOH/eopds/internal/store"
)

type opdsTestPage struct {
	Links        []opds.Link
	Navigation   []opds.Link
	Publications []struct{ Metadata struct{ Title string } }
}

func (p opdsTestPage) href(rel string) string {
	for _, link := range p.Links {
		if link.Rel == rel {
			return link.Href
		}
	}
	return ""
}

func getOPDSPage(t *testing.T, srv *Server, path string, cookies ...*http.Cookie) opdsTestPage {
	t.Helper()
	w := doWithCookies(t, srv, http.MethodGet, path, nil, nil, cookies...)
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/opds+json") {
		t.Fatalf("%s: HTTP %d, Content-Type %q", path, w.Code, w.Header().Get("Content-Type"))
	}
	var page opdsTestPage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	return page
}

func TestOPDSEntityPageLinksKeepPrefixAndFormat(t *testing.T) {
	srv, st := newTestServer(t)
	var books []store.IngestBook
	for i := range 52 {
		name := fmt.Sprintf("А_б %02d", i)
		if i == 0 {
			name = "Ааб"
		}
		books = append(books, store.IngestBook{RelPath: ".", Filename: name + ".fb2", Format: "fb2",
			Title: name, Authors: []string{name}, SeriesTitle: name})
	}
	if res, err := st.ImportBooks(t.Context(), books); err != nil || res.Created != int64(len(books)) {
		t.Fatalf("импорт: %+v, %v", res, err)
	}
	cookies := loginCookies(t, srv)
	for _, kind := range []string{"authors", "series"} {
		t.Run(kind, func(t *testing.T) {
			path := "/opds/" + kind + "?format=json&prefix=" + url.QueryEscape("А_б")
			first := getOPDSPage(t, srv, path, cookies...)
			next := first.href("next")
			if len(first.Navigation) != 50 || next == "" {
				t.Fatalf("первая страница: %d записей, next=%q", len(first.Navigation), next)
			}
			second := getOPDSPage(t, srv, next, cookies...)
			prev := second.href("previous")
			if len(second.Navigation) != 1 || second.Navigation[0].Title != "А_б 51 (1)" || second.href("next") != "" || prev == "" {
				t.Fatalf("вторая страница: %+v", second)
			}
			if second.href("self") != next || first.href("self") != prev {
				t.Fatalf("self не совпадает с переходами: %v, %v", first.Links, second.Links)
			}
			back := getOPDSPage(t, srv, prev, cookies...)
			if len(back.Navigation) != 50 || back.href("next") != next || back.href("previous") != "" {
				t.Fatalf("возврат на первую страницу: %v", back.Links)
			}
		})
	}
}

func TestOPDSVisibleBooksBeforePagination(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := t.Context()
	// Первые 50 по алфавиту и последние 50 по id доступны только с правом.
	books := []store.IngestBook{{RelPath: "other", Filename: "other.fb2", Format: "fb2", Title: "Другая"}}
	for i := range 101 {
		title := fmt.Sprintf("Б книга %02d", i)
		if i >= 51 {
			title = fmt.Sprintf("А книга %02d", i)
		}
		books = append(books, store.IngestBook{RelPath: "test", Filename: title + ".fb2", Format: "fb2",
			Title: title, Restricted: i >= 51, Authors: []string{"Автор"}})
	}
	if res, err := st.ImportBooks(ctx, books); err != nil || res.Created != int64(len(books)) {
		t.Fatalf("импорт: %+v, %v", res, err)
	}
	cats, err := st.ListRootCatalogs(ctx)
	if err != nil || len(cats) != 2 || cats[1].Name != "test" {
		t.Fatalf("каталоги: %+v, %v", cats, err)
	}
	authors, _, err := st.ListAuthors(ctx, "Автор", 1, 1)
	if err != nil || len(authors) != 1 {
		t.Fatalf("авторы: %+v, %v", authors, err)
	}
	reader, _ := ttsUserSession(t, st, "reader")
	for _, tc := range []struct {
		path, firstTitle string
		last             int
	}{
		{"/opds/new?format=json", "Б книга 50", 2},
		{fmt.Sprintf("/opds/books?author=%d&format=json", authors[0].ID), "Б книга 00", 1},
		{"/opds/search?format=json&searchTerms=" + url.QueryEscape("книга"), "Б книга 00", 1},
		{fmt.Sprintf("/opds/catalog/%d?format=json", cats[1].ID), "Б книга 00", 1},
	} {
		t.Run(tc.path, func(t *testing.T) {
			first := getOPDSPage(t, srv, tc.path, reader)
			next := first.href("next")
			if len(first.Publications) != 50 || next == "" {
				t.Fatalf("первая страница: %d книг, next=%q", len(first.Publications), next)
			}
			if title := first.Publications[0].Metadata.Title; title != tc.firstTitle {
				t.Fatalf("первая книга %q, ожидалась %q", title, tc.firstTitle)
			}
			second := getOPDSPage(t, srv, next, reader)
			if len(second.Publications) != tc.last || second.href("next") != "" {
				t.Fatalf("последняя страница: %d книг, ссылки %v", len(second.Publications), second.Links)
			}
			if second.href("self") != next || second.href("previous") == "" || second.href("previous") != first.href("self") {
				t.Fatalf("неверные ссылки: %v, %v", first.Links, second.Links)
			}
			for _, pg := range []opdsTestPage{first, second} {
				for _, book := range pg.Publications {
					if strings.HasPrefix(book.Metadata.Title, "А книга") {
						t.Errorf("недоступная книга: %s", book.Metadata.Title)
					}
				}
			}
		})
	}
	admin := getOPDSPage(t, srv, "/opds/books?format=json", loginCookies(t, srv)...)
	if len(admin.Publications) != 50 || !strings.HasPrefix(admin.Publications[0].Metadata.Title, "А книга") {
		t.Fatal("администратору должна быть видна первая страница с ограниченными книгами")
	}
}
