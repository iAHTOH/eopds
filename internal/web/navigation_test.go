package web

import (
	"encoding/json"
	"net/http"
	"net/url"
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

func TestSearchFormRoutesBySelectedType(t *testing.T) {
	srv, _ := newTestServer(t)
	const query = "Альфа & Бета"
	for by, path := range map[string]string{"author": "/library/authors", "series": "/library/series"} {
		t.Run(by, func(t *testing.T) {
			params := url.Values{"by": {by}, "q": {query}}
			w := do(t, srv, http.MethodGet, "/library/search?"+params.Encode(), nil, nil)
			target, err := url.Parse(w.Header().Get("Location"))
			if err != nil || w.Code != http.StatusSeeOther || target.Path != path || target.Query().Get("prefix") != query {
				t.Fatalf("search by %s returned HTTP %d, redirect %v (err %v)", by, w.Code, target, err)
			}
		})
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
