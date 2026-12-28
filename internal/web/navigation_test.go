package web

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/store"
)

func TestMobileNavigationRolesAndSingleSearch(t *testing.T) {
	srv, _ := newTestServer(t)
	assertMenu := func(headers map[string]string, signedIn bool) {
		t.Helper()
		w := do(t, srv, http.MethodGet, "/library", nil, headers)
		if w.Code != http.StatusOK {
			t.Fatalf("GET /library returned %d", w.Code)
		}
		html := w.Body.String()
		if !strings.Contains(html, `id="mobile-search-slot"`) || strings.Count(html, `<form class="searchbar"`) != 1 {
			t.Fatal("the catalogue must render one search form and a mobile slot")
		}
		_, dialog, ok := strings.Cut(html, `<dialog class="mobile-menu" id="mobile-menu"`)
		menu, _, closed := strings.Cut(dialog, "</dialog>")
		if !ok || !closed || !strings.Contains(menu, `href="/library/authors"`) {
			t.Fatal("the mobile menu must contain the catalogue navigation")
		}
		for _, path := range []string{"/library/shelf", "/messages", "/dashboard", "/settings"} {
			if strings.Contains(menu, `href="`+path+`"`) != signedIn {
				t.Errorf("unexpected access to %q in the mobile menu (admin session: %t)", path, signedIn)
			}
		}
	}
	assertMenu(nil, false)
	assertMenu(map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}, true)
}

func TestSettingsUserRegistrationDate(t *testing.T) {
	srv, _ := newTestServer(t)
	headers := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	page := do(t, srv, http.MethodGet, "/settings?sec=users&lang=ru", nil, headers).Body.String()
	if !regexp.MustCompile(`<time datetime="[^"]+">\d{2}\.\d{2}\.\d{4} \d{2}:\d{2}</time>`).MatchString(page) {
		t.Error("в списке пользователей нет читаемой даты регистрации")
	}
}

func TestSettingsMenuSkipsEmptySections(t *testing.T) {
	srv, _ := newTestServer(t)
	headers := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	for _, path := range []string{"/settings", "/settings?sec=requests", "/settings?sec=invites"} {
		w := do(t, srv, http.MethodGet, path, nil, headers)
		page := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(page, `action="/settings/users/invite"`) ||
			!strings.Contains(page, `href="/settings?sec=users" class="settings-nav-item active"`) {
			t.Errorf("%s: недоступно управление пользователями", path)
		}
		if strings.Contains(page, `href="/settings?sec=requests"`) || strings.Contains(page, `href="/settings?sec=invites"`) {
			t.Errorf("%s: меню содержит ссылки на заглушки", path)
		}
	}
}

func TestSearchFormRoutesBySelectedType(t *testing.T) {
	srv, _ := newTestServer(t)
	const query = "Альфа & Бета"
	for _, mode := range []struct{ by, path, attribute string }{
		{"author", "/library/authors", "q"}, {"series", "/library/series", "prefix"},
	} {
		by := mode.by
		t.Run(by, func(t *testing.T) {
			params := url.Values{"by": {by}, "q": {query}}
			w := do(t, srv, http.MethodGet, "/library/search?"+params.Encode(), nil, nil)
			target, err := url.Parse(w.Header().Get("Location"))
			if err != nil || w.Code != http.StatusSeeOther || target.Path != mode.path || target.Query().Get(mode.attribute) != query {
				t.Fatalf("search by %s returned HTTP %d, redirect %v (err %v)", by, w.Code, target, err)
			}
		})
	}
}

func TestAuthorSearchSuggestsPeopleAndFindsSurnames(t *testing.T) {
	srv, st := newTestServer(t)
	for _, entry := range []struct{ file, title, author string }{
		{"dubrovsky.fb2", "Дубровский", "Александр Пушкин"},
		{"letters.fb2", "Избранные письма", "Александр Пушкин"},
		{"bibliography.fb2", "Пушкин. Библиография", "Иван Петров"},
	} {
		if _, err := st.ImportBook(t.Context(), store.IngestBook{
			RelPath: ".", Filename: entry.file, Format: "fb2", Title: entry.title, Authors: []string{entry.author},
		}); err != nil {
			t.Fatal(err)
		}
	}
	query := url.QueryEscape("ПУШКИН")
	suggestion := do(t, srv, http.MethodGet, "/library/suggest?by=author&q="+query, nil, nil)
	var response suggestResponse
	if err := json.Unmarshal(suggestion.Body.Bytes(), &response); err != nil || suggestion.Code != http.StatusOK || len(response.Items) != 1 {
		t.Fatalf("suggestions HTTP %d = %s (%v)", suggestion.Code, suggestion.Body, err)
	}
	author := response.Items[0]
	if author.ID <= 0 || author.Kind != "author" || author.Title != "Александр Пушкин" {
		t.Fatalf("suggestion = %+v, want the author", author)
	}
	path := fmt.Sprintf("/library/books?author=%d", author.ID)
	result := do(t, srv, http.MethodGet, "/library/authors?q="+query, nil, nil)
	if result.Code != http.StatusOK || !strings.Contains(result.Body.String(), `href="`+path+`">Александр Пушкин`) ||
		!strings.Contains(result.Body.String(), `data-ph="Search by author…" selected`) {
		t.Fatalf("author search returned no link or lost the selected mode (HTTP %d)", result.Code)
	}
	_, books, _ := strings.Cut(do(t, srv, http.MethodGet, path, nil, nil).Body.String(), `<main class="page">`)
	books, _, _ = strings.Cut(books, "</main>")
	if !strings.Contains(books, "Дубровский") || !strings.Contains(books, "Избранные письма") || strings.Contains(books, "Пушкин. Библиография") {
		t.Fatal("author link returned the wrong books")
	}
}

func TestAlphabetFiltersUseOnlyFirstCharacterAndReachTheList(t *testing.T) {
	srv, st := newTestServer(t)
	names := []string{"А", "Л`", "Л_Автор", "Ла Автор", "«Альфа»", "Émile", "7 книг"}
	for i := 0; i < libSplitMin; i++ {
		names = append(names, fmt.Sprintf("Або %03d", i))
	}
	var books []store.IngestBook
	for i, name := range names {
		books = append(books, store.IngestBook{
			RelPath: ".", Filename: fmt.Sprintf("index-%d.fb2", i), Format: "fb2", Title: name, Authors: []string{name}, SeriesTitle: name,
		})
	}
	if result, err := st.ImportBooks(t.Context(), books); err != nil || result.Created != int64(len(books)) {
		t.Fatalf("import returned %+v (%v)", result, err)
	}
	links := regexp.MustCompile(`<a(?: href="([^"]+)" class="book-title"| class="book-title" href="([^"]+)")>(?:<b>)?([^<]+)(?:</b>)?</a>`)
	index := func(t *testing.T, path string) map[string]string {
		t.Helper()
		w := do(t, srv, http.MethodGet, path, nil, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d", path, w.Code)
		}
		_, body, _ := strings.Cut(w.Body.String(), `<main class="page">`)
		body, _, _ = strings.Cut(body, "</main>")
		result := map[string]string{}
		for _, match := range links.FindAllStringSubmatch(body, -1) {
			result[html.UnescapeString(match[3])] = html.UnescapeString(match[1] + match[2])
		}
		return result
	}
	for _, section := range []string{"books", "authors", "series"} {
		t.Run(section, func(t *testing.T) {
			path := "/library/" + section
			root := index(t, path+"?lang=1")
			if len(root) != 2 || root["А"] == "" || root["Л"] == "" {
				t.Fatalf("Cyrillic index: %v", root)
			}
			if other := index(t, path+"?lang=9"); len(other) != 1 || other["«"] == "" {
				t.Fatalf("other index: %v", other)
			}
			if latin := index(t, path+"?lang=2"); len(latin) != 1 || latin["É"] == "" {
				t.Fatalf("Latin index: %v", latin)
			}
			if digits := index(t, path+"?lang=3"); len(digits) != 1 || digits["7"] == "" {
				t.Fatalf("digit index: %v", digits)
			}
			second := index(t, root["А"])
			if !strings.Contains(second["А"], "exact=1") || !strings.Contains(second["АБ"], "chars=") {
				t.Fatalf("second level: %v", second)
			}
			if short := index(t, second["А"]); len(short) != 1 || short["А"] == "" {
				t.Fatalf("short title: %v", short)
			}
			third := index(t, second["АБ"])
			if !strings.Contains(third["АБО"], "prefix=") {
				t.Fatalf("third level must link to the list: %v", third)
			}
			ending := index(t, path+"?lang=1&chars="+url.QueryEscape("л"))
			if ending["Л`"] == "" || ending["Л_"] == "" {
				t.Fatalf("non-Cyrillic second character: %v", ending)
			}
			if literal := index(t, ending["Л_"]); len(literal) != 1 || literal["Л_Автор"] == "" {
				t.Fatalf("underscore must be literal: %v", literal)
			}
		})
	}
}

func TestSeriesSearchIgnoresAlphabetAndKeepsMode(t *testing.T) {
	srv, st := newTestServer(t)
	_, err := st.ImportBook(t.Context(), store.IngestBook{
		RelPath: ".", Filename: "world.fb2", Format: "fb2", Title: "Океан", SeriesTitle: "Мир вокруг нас",
	})
	if err != nil {
		t.Fatal(err)
	}
	w := do(t, srv, http.MethodGet, "/library/search?by=series&q="+url.QueryEscape("Мир"), nil, nil)
	for _, filter := range []string{"0", "1", "2", "3", "9"} {
		res := do(t, srv, http.MethodGet, w.Header().Get("Location"), nil, map[string]string{"Cookie": "lang_num=" + filter})
		page := res.Body.String()
		if !strings.Contains(page, `>Мир вокруг нас</a>`) || !strings.Contains(page, `name="q" value="Мир"`) ||
			!regexp.MustCompile(`<option value="series"[^>]* selected`).MatchString(page) {
			t.Errorf("фильтр %s: потеряна серия, запрос или режим поиска", filter)
		}
	}
}

func TestUILanguagePreservesExplicitAlphabet(t *testing.T) {
	srv, st := newTestServer(t)
	for _, title := range []string{"Ocean", "Океан"} {
		if _, err := st.ImportBook(t.Context(), store.IngestBook{
			RelPath: ".", Filename: title + ".fb2", Format: "fb2", Title: title,
		}); err != nil {
			t.Fatal(err)
		}
	}
	w := do(t, srv, http.MethodGet, "/library/books?alphabet=2&lang=ru", nil, map[string]string{"Cookie": "lang_num=1"})
	page := w.Body.String()
	if !strings.Contains(page, `<html lang="ru">`) || !strings.Contains(page, `class="book-title">O</a>`) || strings.Contains(page, `class="book-title">О</a>`) {
		t.Error("смена языка интерфейса сбросила латинский указатель")
	}
}

func TestSeriesSuggestionsIncludeTheSeriesName(t *testing.T) {
	srv, st := newTestServer(t)
	book, err := st.ImportBook(t.Context(), store.IngestBook{
		RelPath: ".", Filename: "sea.fb2", Format: "fb2", Title: "Across the ocean",
		SeriesTitle: "Путешествия",
	})
	if err != nil {
		t.Fatal(err)
	}
	w := do(t, srv, http.MethodGet, "/library/suggest?by=series&q="+url.QueryEscape("утеше"), nil, nil)
	var response struct{ Items []suggestItem }
	err = json.Unmarshal(w.Body.Bytes(), &response)
	if w.Code != http.StatusOK || err != nil || len(response.Items) != 1 {
		t.Fatalf("series suggestions HTTP %d = %s (%v)", w.Code, w.Body, err)
	}
	item := response.Items[0]
	if item.ID != book.BookID || len(item.Series) != 1 || item.Series[0] != "Путешествия" {
		t.Fatalf("suggestion = %+v, want the book and its series name", item)
	}
}
