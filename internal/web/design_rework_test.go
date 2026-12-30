package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/store"
)

// Именные закладки, прогресс чтения, оглавление FB2 и поиск «Везде».
func TestReaderTOCBookmarksAndWideSearch(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	dir := t.TempDir()
	const fb2 = `<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
<description><title-info><book-title>Книга</book-title></title-info></description>
<body>
<section><title><p>Часть первая</p></title><p>Текст первой части.</p></section>
<section><title><p>Глава вторая</p></title><p>Текст второй части.</p></section>
</body>
</FictionBook>`
	if err := os.WriteFile(filepath.Join(dir, "novel.fb2"), []byte(fb2), 0o600); err != nil {
		t.Fatal(err)
	}
	book, err := st.ImportBook(ctx, store.IngestBook{
		BookPath: "//" + dir, RelPath: ".", Filename: "novel.fb2", Format: "fb2",
		Title: "Книга", Authors: []string{"Иван Иванов"}, SeriesTitle: "Сага",
	})
	if err != nil {
		t.Fatal(err)
	}
	path := "/library/book/" + itoa64(book.BookID)
	hdr := adminHdr()

	// Оглавление FB2 отдаётся отдельным JSON.
	tocResp := do(t, srv, http.MethodGet, path+"/toc", nil, hdr)
	var toc struct {
		Items []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
			Level int    `json:"level"`
		} `json:"items"`
	}
	if tocResp.Code != http.StatusOK || json.Unmarshal(tocResp.Body.Bytes(), &toc) != nil {
		t.Fatalf("TOC: HTTP %d %s", tocResp.Code, tocResp.Body)
	}
	if len(toc.Items) != 2 || toc.Items[0].Title != "Часть первая" || toc.Items[0].ID == "" ||
		toc.Items[1].Title != "Глава вторая" {
		t.Fatalf("TOC items: %+v", toc.Items)
	}

	// Именная закладка.
	add := do(t, srv, http.MethodPost, path+"/bookmarks",
		url.Values{"position": {"percent:15.00"}, "note": {"Закладка"}}, hdr)
	if add.Code != http.StatusCreated {
		t.Fatalf("add bookmark: HTTP %d %s", add.Code, add.Body)
	}
	var created struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(add.Body.Bytes(), &created); err != nil || created.ID <= 0 {
		t.Fatalf("created bookmark: %s, %v", add.Body, err)
	}

	// Прогресс чтения не должен подменяться закладкой.
	if saved := do(t, srv, http.MethodPost, path+"/progress",
		url.Values{"position": {"percent:42.50"}}, hdr); saved.Code != http.StatusNoContent {
		t.Fatalf("save progress: HTTP %d", saved.Code)
	}
	listResp := do(t, srv, http.MethodGet, path+"/bookmarks", nil, hdr)
	var list struct {
		Items []struct {
			ID       int64  `json:"id"`
			Position string `json:"position"`
			Note     string `json:"note"`
		} `json:"items"`
	}
	if listResp.Code != http.StatusOK || json.Unmarshal(listResp.Body.Bytes(), &list) != nil {
		t.Fatalf("list bookmarks: HTTP %d %s", listResp.Code, listResp.Body)
	}
	if len(list.Items) != 1 || list.Items[0].Note != "Закладка" || list.Items[0].Position != "percent:15.00" {
		t.Fatalf("bookmarks: %+v", list.Items)
	}
	read := do(t, srv, http.MethodGet, path+"/read", nil, hdr)
	if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), `data-start="42.50"`) {
		t.Fatalf("прогресс не восстановлен в читалке: HTTP %d", read.Code)
	}

	// Удаление закладки не затрагивает прогресс.
	del := do(t, srv, http.MethodPost, path+"/bookmarks/"+itoa64(created.ID)+"/delete", url.Values{}, hdr)
	if del.Code != http.StatusOK {
		t.Fatalf("delete bookmark: HTTP %d %s", del.Code, del.Body)
	}
	listResp = do(t, srv, http.MethodGet, path+"/bookmarks", nil, hdr)
	if err := json.Unmarshal(listResp.Body.Bytes(), &list); err != nil || len(list.Items) != 0 {
		t.Fatalf("bookmarks после удаления: %s, %v", listResp.Body, err)
	}
	read = do(t, srv, http.MethodGet, path+"/read", nil, hdr)
	if !strings.Contains(read.Body.String(), `data-start="42.50"`) {
		t.Fatal("удаление закладки затёрло прогресс чтения")
	}

	// Режим «Везде» ищет по названию, автору и серии.
	for _, q := range []string{"книга", "иванов", "сага"} {
		res := do(t, srv, http.MethodGet, "/library/search?by=all&q="+url.QueryEscape(q), nil, nil)
		if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "Книга") {
			t.Errorf("поиск «Везде» по %q: HTTP %d", q, res.Code)
		}
	}
}
