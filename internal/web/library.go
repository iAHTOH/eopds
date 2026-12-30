package web

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/iAHTOH/eopds/internal/store"
)

// Размеры/пороги как в старом веб-интерфейсе (EOPDS_MAXITEMS / EOPDS_SPLITITEMS).
const (
	libPageSize  = 60  // книг/сущностей на страницу
	libSplitMin  = 300 // порог для перехода на под-уровень
	libMaxDepth  = 3   // максимум уровней детализации префикса
	libPageLinks = 3   // половина окна ссылок пагинации
)

// langNames — подписи языковых фильтров (как в старом меню).
var langNames = map[int]string{
	1: "lang.cyrillic",
	2: "lang.latin",
	3: "lang.digits",
	9: "lang.other",
}

func (s *Server) libData(r *http.Request, section string) map[string]any {
	data := s.baseData(r)
	data["Nav"] = "library"
	data["LibSection"] = section
	data["MobileSearch"] = true
	data["LangMenu"] = langMenu
	return data
}

// langMenu — пункты языкового подменю (как в старом меню).
var langMenu = []LangTab{
	{Code: 1, Label: "lang.cyrillic"},
	{Code: 2, Label: "lang.latin"},
	{Code: 3, Label: "lang.digits"},
	{Code: 9, Label: "lang.other"},
	{Code: 0, Label: "lang.all"},
}

// parseLang читает числовой фильтр указателя отдельно от локали интерфейса.
func parseLang(r *http.Request) int {
	params := r.URL.Query()
	raw := params.Get("lang")
	if isUILang(raw) {
		raw = params.Get("alphabet")
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		if c, err := r.Cookie("lang_num"); err == nil {
			v, _ = strconv.Atoi(c.Value)
		}
	}
	switch v {
	case 1, 2, 3, 9:
		return v
	default:
		return 0
	}
}

// pageParam читает ?page= (>=1).
func pageParam(r *http.Request) int {
	if v, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && v > 0 {
		return v
	}
	return 1
}

func atoi64(s string) int64 {
	v, _ := strconv.ParseInt(s, 10, 64)
	return v
}

// bookSortParam нормализует ?sort= списка книг: title|date|rating.
func bookSortParam(r *http.Request, def string) string {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("sort"))) {
	case "date", "rating", "title":
		return strings.ToLower(strings.TrimSpace(r.URL.Query().Get("sort")))
	default:
		return def
	}
}

// setupListView нормализует режим списка (compact|detailed), запоминает выбор
// в cookie и готовит ссылки переключения и сортировки с сохранением фильтров.
func (s *Server) setupListView(w http.ResponseWriter, r *http.Request, data map[string]any) {
	view := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("view")))
	if view != "compact" && view != "detailed" {
		view = ""
		if c, err := r.Cookie("lib_view"); err == nil {
			if c.Value == "compact" || c.Value == "detailed" {
				view = c.Value
			}
		}
	}
	if view == "" {
		view = "detailed"
	}
	if q := r.URL.Query().Get("view"); q == "compact" || q == "detailed" {
		http.SetCookie(w, &http.Cookie{
			Name: "lib_view", Value: q, Path: "/", MaxAge: 31536000,
			SameSite: http.SameSiteLaxMode, HttpOnly: false,
		})
	}
	cloneURL := func(param, value string) string {
		q := r.URL.Query()
		if value == "" {
			q.Del(param)
		} else {
			q.Set(param, value)
		}
		q.Del("page")
		enc := q.Encode()
		if enc == "" {
			return r.URL.Path
		}
		return r.URL.Path + "?" + enc
	}
	data["ListView"] = view
	data["ListViewCompact"] = view == "compact"
	data["ViewCompactURL"] = cloneURL("view", "compact")
	data["ViewDetailedURL"] = cloneURL("view", "detailed")
	data["SortURLs"] = map[string]string{
		"title":  cloneURL("sort", "title"),
		"date":   cloneURL("sort", "date"),
		"rating": cloneURL("sort", "rating"),
	}
}

// attachListStates подставляет для авторизованного пользователя отметку
// «на полке» и прогресс чтения в элементы списка книг.
func (s *Server) attachListStates(r *http.Request, st store.Store, page *store.LibraryPage) {
	u := currentUser(r)
	if u == nil || st == nil || page == nil || len(page.Items) == 0 {
		return
	}
	ids := make([]int64, 0, len(page.Items))
	for _, b := range page.Items {
		ids = append(ids, b.ID)
	}
	states, err := st.UserBookStates(r.Context(), u.ID, ids)
	if err != nil {
		s.log.Debug("library: user book states", "err", err)
		return
	}
	for i := range page.Items {
		if state, ok := states[page.Items[i].ID]; ok {
			page.Items[i].OnShelf = state.OnShelf
			page.Items[i].ReadPercent = state.ReadPercent
			page.Items[i].ReadPosition = state.ReadPosition
		}
	}
}

type PrefixRow struct {
	Key   string
	Count int64
	URL   string
}

type LangTab struct {
	Code   int
	Label  string
	Active bool
}

func (s *Server) buildLangTabs(r *http.Request, section string, cur int) []LangTab {
	order := []int{0, 1, 2, 3, 9}
	tabs := make([]LangTab, 0, len(order))
	for _, code := range order {
		label := "lang.all"
		if code != 0 {
			label = langNames[code]
		}
		tabs = append(tabs, LangTab{Code: code, Label: label, Active: code == cur})
	}
	return tabs
}

func (s *Server) libSectionBase(section string) string {
	switch section {
	case "authors":
		return "/library/authors"
	case "series":
		return "/library/series"
	case "genres":
		return "/library/genres"
	default:
		return "/library/books"
	}
}

// buildPrefixRows формирует строки указателя (префиксы length) для секции.
// kind: books|authors|series. prefix — уже набранный префикс. lang — фильтр.
func (s *Server) buildPrefixRows(ctx context.Context, st store.Store, section string,
	length int, prefix string, lang int) []PrefixRow {
	var items []store.AlphabetItem
	var err error
	switch section {
	case "authors":
		items, err = st.PrefixIndex(ctx, "authors", "search_full_name", length, prefix, lang)
	case "series":
		items, err = st.PrefixIndex(ctx, "series", "search_title", length, prefix, lang)
	default:
		items, err = st.BookByPrefixIndex(ctx, length, prefix, lang)
	}
	if err != nil {
		s.log.Error("library: alphabet", "section", section, "err", err)
		return nil
	}
	base := s.libSectionBase(section)
	rows := make([]PrefixRow, 0, len(items))
	for _, it := range items {
		q := url.Values{"lang": {strconv.Itoa(lang)}}
		short := utf8.RuneCountInString(it.Key) < length
		if short || it.Count < libSplitMin || length >= libMaxDepth {
			q.Set("prefix", it.Key)
			q.Set("page", "1")
			if short {
				q.Set("exact", "1")
			}
		} else {
			q.Set("chars", it.Key)
		}
		rows = append(rows, PrefixRow{Key: strings.ToUpper(it.Key), Count: it.Count, URL: base + "?" + q.Encode()})
	}
	return rows
}

func (s *Server) handleLibraryIndex(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil {
		http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
		return
	}
	data := s.libData(r, "catalogs")
	s.render(w, r, "library", data)
}

// handleLibrarySuggest — JSON-подсказки для живого поиска (autocomplete).
// GET /library/suggest?q=...&by=title|author|series
func (s *Server) handleLibrarySuggest(w http.ResponseWriter, r *http.Request) {
	out := suggestResponse{Items: []suggestItem{}}
	st := s.getStore()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	by := r.URL.Query().Get("by")
	if st == nil || utf8.RuneCountInString(q) < 2 {
		writeJSON(w, http.StatusOK, out)
		return
	}
	if by == "author" {
		authors, err := st.SuggestAuthors(r.Context(), q, 5)
		if err != nil {
			s.log.Error("library: suggest authors", "err", err)
			writeJSON(w, http.StatusInternalServerError, out)
			return
		}
		for _, author := range authors {
			out.Items = append(out.Items, suggestItem{ID: author.ID, Title: author.Name, Kind: "author"})
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	books, err := st.SuggestBooks(r.Context(), q, by, 5)
	if err != nil {
		s.log.Error("library: suggest", "err", err)
		writeJSON(w, http.StatusInternalServerError, out)
		return
	}
	for _, b := range books {
		names := make([]string, 0, len(b.Authors))
		for _, a := range b.Authors {
			names = append(names, a.Name)
		}
		var series []string
		if by == "series" {
			for _, entry := range b.Series {
				series = append(series, entry.Title)
			}
		}
		out.Items = append(out.Items, suggestItem{
			ID:         b.ID,
			Title:      b.Title,
			Authors:    names,
			Series:     series,
			Annotation: trimText(b.Annotation, 240),
			Format:     b.Format,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

type suggestResponse struct {
	Items []suggestItem `json:"items"`
}

type suggestItem struct {
	ID         int64    `json:"id"`
	Title      string   `json:"title"`
	Kind       string   `json:"kind,omitempty"`
	Authors    []string `json:"authors,omitempty"`
	Series     []string `json:"series,omitempty"`
	Annotation string   `json:"annotation,omitempty"`
	Format     string   `json:"format,omitempty"`
}

// handleLibraryCatalog показывает содержимое каталога/папки: подэлементы
// (вложенные папки, zip) и книги, лежащие непосредственно в этом узле.
func (s *Server) handleLibraryCatalog(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil {
		http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
		return
	}
	id := atoi64(r.PathValue("id"))
	cat, err := st.GetCatalog(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	children, err := st.ListChildCatalogs(r.Context(), id)
	if err != nil {
		s.log.Error("library: child catalogs", "err", err)
	}
	page := pageParam(r)
	sort := bookSortParam(r, "title")
	catID := id
	books, err := st.ListBooks(r.Context(), store.BooksFilter{CatalogID: &catID, Sort: sort}, page, libPageSize)
	if err != nil {
		s.log.Error("library: catalog books", "err", err)
	}
	s.attachListStates(r, st, &books)
	data := s.libData(r, "catalogs")
	data["Catalog"] = cat
	data["Children"] = children
	data["ShowList"] = true
	data["Page"] = books
	data["Sort"] = sort
	data["Breadcrumbs"] = s.buildCatalogCrumbs(r, st, cat)
	data["Pagination"] = buildPagination(r.URL.Path, r, books.Page, books.Pages)
	s.setupListView(w, r, data)
	s.render(w, r, "library_catalog", data)
}

// buildCatalogCrumbs строит хлебные крошки от корня до текущего каталога.
func (s *Server) buildCatalogCrumbs(r *http.Request, st store.Store, cat store.Catalog) []Crumb {
	var chain []store.Catalog
	cur := cat
	for {
		chain = append([]store.Catalog{cur}, chain...)
		if cur.ParentID == 0 {
			break
		}
		parent, err := st.GetCatalog(r.Context(), cur.ParentID)
		if err != nil {
			break
		}
		cur = parent
	}
	crumbs := []Crumb{{Label: "cat.catalogs", URL: "/library"}}
	for i, c := range chain {
		label := c.Name
		if label == "." {
			label = "lib.root"
		}
		if i == len(chain)-1 {
			crumbs = append(crumbs, Crumb{Label: label})
		} else {
			crumbs = append(crumbs, Crumb{Label: label, URL: "/library/catalog/" + itoa64(c.ID)})
		}
	}
	return crumbs
}

// handleLibraryBooks — книги: указатель префиксов / список по prefix.
func (s *Server) handleLibraryBooks(w http.ResponseWriter, r *http.Request) {
	s.handleLibraryEntity(w, r, "books")
}

func (s *Server) handleLibraryAuthors(w http.ResponseWriter, r *http.Request) {
	s.handleLibraryEntity(w, r, "authors")
}

func (s *Server) handleLibrarySeries(w http.ResponseWriter, r *http.Request) {
	s.handleLibraryEntity(w, r, "series")
}

func (s *Server) handleLibraryEntity(w http.ResponseWriter, r *http.Request, section string) {
	st := s.getStore()
	if st == nil {
		http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
		return
	}
	lang := parseLang(r)
	params := r.URL.Query()
	chars, prefix := params.Get("chars"), params.Get("prefix")
	// Поиск из шапки не ограничен алфавитом последнего открытого указателя.
	seriesSearch := section == "series" && params.Get("by") == "series" && prefix != ""
	if seriesSearch {
		lang = 0
	}
	if !store.MatchesAlphabet(chars, lang) {
		chars = ""
	}
	if !store.MatchesAlphabet(prefix, lang) {
		prefix = ""
	}
	if prefix == "" && utf8.RuneCountInString(chars) >= libMaxDepth {
		prefix = chars
	}
	query := ""
	if section == "authors" {
		query = strings.TrimSpace(params.Get("q"))
	}
	data := s.libData(r, section)
	// data["Lang"] оставляем локалью интерфейса (ru/en) из baseData;
	// числовой языковой фильтр храним отдельно, чтобы не ломать язык сайта.
	data["LangFilter"] = lang
	data["LangTabs"] = s.buildLangTabs(r, section, lang)

	// Список книг/сущностей по префиксу.
	// Фильтр книг по автору/серии/жанру (переход из списков сущностей).
	authorID := atoi64(params.Get("author"))
	seriesID := atoi64(params.Get("series"))
	genreID := atoi64(params.Get("genre"))
	if section == "books" && (authorID != 0 || seriesID != 0 || genreID != 0) {
		page := pageParam(r)
		sort := bookSortParam(r, "title")
		pg, err := st.ListBooks(r.Context(), store.BooksFilter{AuthorID: authorID, SeriesID: seriesID, GenreID: genreID, Sort: sort}, page, libPageSize)
		if err != nil {
			s.log.Error("library: filter books", "err", err)
		}
		s.attachListStates(r, st, &pg)
		data["ShowList"] = true
		data["Page"] = pg
		data["Sort"] = sort
		data["Breadcrumbs"] = []Crumb{{Label: "lib.tab_books", URL: "/library/books"}}
		data["Pagination"] = buildPagination(r.URL.Path, r, pg.Page, pg.Pages)
		s.setupListView(w, r, data)
		s.render(w, r, templateFor(section), data)
		return
	}

	if prefix != "" || query != "" {
		page := pageParam(r)
		exact := params.Get("exact") == "1"
		data["ShowList"] = true
		data["Prefix"] = prefix
		data["Breadcrumbs"] = s.buildCrumbs(section, lang, prefix)
		if section == "books" {
			sort := bookSortParam(r, "title")
			pg, err := st.ListBooks(r.Context(), store.BooksFilter{Letter: prefix, ExactLetter: exact, Sort: sort}, page, libPageSize)
			if err != nil {
				s.log.Error("library: books by prefix", "err", err)
			}
			s.attachListStates(r, st, &pg)
			data["Page"] = pg
			data["Sort"] = sort
			data["Pagination"] = buildPagination(r.URL.Path, r, pg.Page, pg.Pages)
			s.setupListView(w, r, data)
		} else {
			var items []store.NamedItem
			var total int64
			var err error
			switch {
			case query != "":
				data["Query"] = query
				data["SearchBy"] = "author"
				data["Breadcrumbs"] = []Crumb{{Label: "lib.tab_authors", URL: "/library/authors"}, {Label: "lib.search_results"}}
				items, total, err = st.SearchAuthors(r.Context(), query, page, libPageSize)
			case section == "authors":
				items, total, err = st.ListAuthorsByPrefix(r.Context(), prefix, exact, page, libPageSize)
			default:
				if seriesSearch {
					data["Query"] = prefix
					data["SearchBy"] = "series"
					data["Breadcrumbs"] = []Crumb{{Label: "lib.tab_series", URL: "/library/series"}, {Label: "lib.search_results"}}
				}
				items, total, err = st.ListSeriesByPrefix(r.Context(), prefix, exact, page, libPageSize)
			}
			if err != nil {
				s.log.Error("library: list entities", "err", err)
			}
			pages := int((total + libPageSize - 1) / libPageSize)
			data["Items"] = items
			data["Total"] = total
			data["Pagination"] = buildPagination(r.URL.Path, r, page, pages)
		}
		s.render(w, r, templateFor(section), data)
		return
	}

	level := utf8.RuneCountInString(chars) + 1
	rows := s.buildPrefixRows(r.Context(), st, section, level, chars, lang)
	data["ShowList"] = false
	data["PrefixRows"] = rows
	data["Breadcrumbs"] = s.buildCrumbs(section, lang, chars)
	data["Title"] = "nav.library"
	s.render(w, r, templateFor(section), data)
}

func templateFor(section string) string {
	switch section {
	case "authors":
		return "library_authors"
	case "series":
		return "library_series"
	default:
		return "library_books"
	}
}

type Crumb struct {
	Label string
	URL   string // пусто — текущая (без ссылки)
}

// buildCrumbs строит breadcrumbs: Раздел / Выбор / <язык> / <префикс...>.
func (s *Server) buildCrumbs(section string, lang int, prefix string) []Crumb {
	base := s.libSectionBase(section)
	sectionLabel := map[string]string{"books": "lib.tab_books", "authors": "lib.tab_authors", "series": "lib.tab_series"}[section]
	crumbs := []Crumb{{Label: sectionLabel, URL: base + "?lang=" + strconv.Itoa(lang)}}
	langLabel := "lang.all"
	if lang != 0 {
		langLabel = langNames[lang]
	}
	crumbs = append(crumbs, Crumb{Label: langLabel, URL: base + "?lang=" + strconv.Itoa(lang)})
	letters := []rune(prefix)
	for i := range letters {
		sub := string(letters[:i+1])
		crumb := Crumb{Label: strings.ToUpper(sub)}
		if i < len(letters)-1 {
			q := url.Values{"lang": {strconv.Itoa(lang)}, "chars": {sub}}
			crumb.URL = base + "?" + q.Encode()
		}
		crumbs = append(crumbs, crumb)
	}
	return crumbs
}

// handleLibraryGenres — жанры, сгруппированные по разделам FictionBook.
func (s *Server) handleLibraryGenres(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil {
		http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
		return
	}
	data := s.libData(r, "genres")
	groups, err := st.GenreCatalogue(r.Context(), false)
	if err != nil {
		s.log.Error("library: genres", "err", err)
	}
	data["GenreGroups"] = groups
	s.render(w, r, "library_genres", data)
}

func (s *Server) handleLibraryBook(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil {
		http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
		return
	}
	id := atoi64(r.PathValue("id"))
	book, err := st.GetBook(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := st.LoadBookMetadata(r.Context(), &book); err != nil {
		s.log.Debug("library: load book metadata", "book_id", id, "err", err)
	}
	data := s.libData(r, "books")
	data["Book"] = book
	u := currentUser(r)
	if u != nil && rank(u.Role, u.IsRoot) >= 2 && !u.MustChangePassword {
		groups, err := st.GenreCatalogue(r.Context(), true)
		if err != nil {
			s.log.Warn("library: load genre editor", "err", err)
		} else {
			data["GenreGroups"] = groups
			data["GenreEditorStandalone"] = r.URL.Query().Get("edit_genres") == "1"
			selected := make(map[int64]bool, len(book.Genres))
			for _, g := range book.Genres {
				selected[g.ID] = true
			}
			data["SelectedGenres"] = selected
		}
	}
	// Можно ли получить файл: для ограниченных книг шаблон показывает
	// плашку вместо кнопок скачивания (проверка в обработчике — mayDownloadBook).
	data["CanDownloadBook"] = mayDownloadBook(u, book)
	data["CanReadBook"] = readerKind(book.Format) != ""
	if u != nil {
		if states, err := st.UserBookStates(r.Context(), u.ID, []int64{book.ID}); err == nil {
			if state, ok := states[book.ID]; ok {
				data["OnShelf"] = state.OnShelf
				data["ReadPercent"] = state.ReadPercent
				data["HasReadingProgress"] = state.ReadPosition != ""
			}
		}
	}
	// Одноразовые сообщения после оценки/отзыва.
	if k := takeFlash(w, r, "book", "ok"); k != "" {
		data["FlashOK"] = s.tr(r)(k)
	}
	if k := takeFlash(w, r, "book", "err"); k != "" {
		data["FlashErr"] = s.tr(r)(k)
	}
	s.attachBookReviews(r, data, book.ID)
	s.render(w, r, "library_book", data)
}

// handleLibrarySearch — поиск по названию или переход к указателю по префиксу.
func (s *Server) handleLibrarySearch(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil {
		http.Redirect(w, r, "/dashboard", http.StatusSeeOther)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	by := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("by")))
	switch by {
	case "author", "series", "all", "title":
	default:
		by = "title"
	}
	if q != "" {
		switch by {
		case "author":
			http.Redirect(w, r, "/library/authors?q="+url.QueryEscape(q), http.StatusSeeOther)
			return
		case "series":
			http.Redirect(w, r, "/library/series?by=series&prefix="+url.QueryEscape(q), http.StatusSeeOther)
			return
		}
	}
	data := s.libData(r, "books")
	data["Query"] = q
	data["SearchBy"] = by
	data["ShowList"] = true
	if q != "" {
		page := pageParam(r)
		sort := bookSortParam(r, "title")
		var filter store.BooksFilter
		if by == "all" {
			filter.AnyContains = q
		} else {
			filter.TitleContains = q
		}
		filter.Sort = sort
		pg, err := st.ListBooks(r.Context(), filter, page, libPageSize)
		if err != nil {
			s.log.Error("library: search", "err", err)
		}
		s.attachListStates(r, st, &pg)
		data["Page"] = pg
		data["Sort"] = sort
		data["Breadcrumbs"] = []Crumb{{Label: "lib.tab_books", URL: "/library/books"}, {Label: "lib.search_results"}}
		data["Pagination"] = buildPagination(r.URL.Path, r, pg.Page, pg.Pages)
	}
	s.setupListView(w, r, data)
	s.render(w, r, "library_books", data)
}

type PageLink struct {
	Num int
	URL string
	Cur bool
	Dot bool
}

type Pagination struct {
	Page    int
	Pages   int
	Prev    string
	Next    string
	HasPrev bool
	HasNext bool
	Links   []PageLink
}

// buildPagination формирует окно ссылок, сохраняя прочие query-параметры.
func buildPagination(path string, r *http.Request, page, pages int) Pagination {
	p := Pagination{Page: page, Pages: pages, HasPrev: page > 1, HasNext: page < pages}
	mkURL := func(n int) string {
		q := r.URL.Query()
		q.Set("page", strconv.Itoa(n))
		return path + "?" + q.Encode()
	}
	if p.HasPrev {
		p.Prev = mkURL(page - 1)
	}
	if p.HasNext {
		p.Next = mkURL(page + 1)
	}
	include := func(n int) bool {
		return n == 1 || n == pages || (n >= page-libPageLinks && n <= page+libPageLinks)
	}
	last := 0
	for n := 1; n <= pages; n++ {
		if !include(n) {
			continue
		}
		if last != 0 && n-last > 1 {
			p.Links = append(p.Links, PageLink{Dot: true})
		}
		p.Links = append(p.Links, PageLink{Num: n, URL: mkURL(n), Cur: n == page})
		last = n
	}
	return p
}

// handleBookDownload отдаёт файл книги авторизованному пользователю.
// GET /library/book/{id}/download?fmt=<fmt> — поток файла (с диска или из ZIP)
// как вложение. fmt: пусто/"<исходный>" — как есть; "fb2+zip" — ZIP;
// "epub"/"epub3"/"epub2"/"kepub" — конвертация FB2->EPUB (см. roadmap);
// прочие форматы (azw8/kfx/pdf/txt/md) пока 404 (конвертер не подключён).
func (s *Server) handleBookDownload(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil {
		http.NotFound(w, r)
		return
	}
	id := atoi64(r.PathValue("id"))
	book, err := st.GetBook(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// Ограниченный доступ: книга изъята из публичного каталога, файл
	// выдаётся только по праву (модератор/админ или users.allow_adult).
	if !mayDownloadBook(currentUser(r), book) {
		s.denyRestrictedBooks(w, r)
		return
	}

	fmtParam := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("fmt")))

	// Штатно: скачивание кладёт книгу на полку пользователя (для будущей
	// «книжной полки»). Ошибку не прерываем — она не критична для выдачи файла.
	if u := currentUser(r); u != nil {
		if err := st.AddToShelf(r.Context(), u.ID, id); err != nil {
			s.log.Error("library: add to shelf", "id", id, "err", err)
		}
	}

	src, err := st.BookFile(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer src.Reader.Close()

	base := downloadBaseName(book)
	downloadCtx := context.WithoutCancel(r.Context())
	switch fmtParam {
	case "", strings.ToLower(book.Format):
		// Отдать исходный файл как есть.
		name := base + "." + book.Format
		if !strings.EqualFold(book.Format, "fb2") && src.Filename != "" {
			name = filepath.Base(src.Filename)
		}
		w.Header().Set("Content-Type", src.ContentType)
		if src.Size >= 0 {
			w.Header().Set("Content-Length", itoa64(src.Size))
		}
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
		if _, err := io.Copy(w, src.Reader); err != nil {
			s.log.Error("library: download", "id", id, "err", err)
		} else {
			s.recordDownload(downloadCtx, book, book.Format)
		}
	case "fb2+zip", "zip":
		// Упаковать файл в ZIP на лету. Имя внутри архива — с расширением книги.
		data, err := io.ReadAll(src.Reader)
		if err != nil {
			s.log.Error("library: download read", "id", id, "err", err)
			http.Error(w, "read error", http.StatusInternalServerError)
			return
		}
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		entry, err := zw.Create(base + "." + book.Format)
		if err != nil {
			http.Error(w, "zip error", http.StatusInternalServerError)
			return
		}
		if _, err := entry.Write(data); err != nil {
			http.Error(w, "zip error", http.StatusInternalServerError)
			return
		}
		if err := zw.Close(); err != nil {
			http.Error(w, "zip error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Length", itoa64(int64(buf.Len())))
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(base+".zip"))
		_, _ = w.Write(buf.Bytes())
		s.recordDownload(downloadCtx, book, "fb2+zip")
	case "epub", "epub3", "epub2", "kepub":
		// Конвертация в EPUB из FB2. Версия: epub2 -> 2.0, прочее -> 3.0.
		// (Kobo читает EPUB3; koboSpan-разметка — отдельная задача.)
		if !strings.EqualFold(book.Format, "fb2") {
			http.NotFound(w, r)
			return
		}
		ver := "3.0"
		ext := ".epub"
		kobo := false
		if fmtParam == "epub2" {
			ver = "2.0"
		}
		if fmtParam == "kepub" {
			ext = ".kepub.epub"
			kobo = true
		}
		data, err := bookToEPUB(r.Context(), st, book, ver, kobo)
		if err != nil {
			s.log.Error("library: epub build", "id", id, "err", err)
			http.Error(w, "epub error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/epub+zip")
		w.Header().Set("Content-Length", itoa64(int64(len(data))))
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(base+ext))
		_, _ = w.Write(data)
		s.recordDownload(downloadCtx, book, fmtParam)
	default:
		// Конвертация в другие форматы — не подключена (см. roadmap).
		http.NotFound(w, r)
	}
}

// downloadBaseName формирует имя файла для скачивания из названия книги
// (без расширения), безопасное для заголовков.
func downloadBaseName(b store.LibraryBook) string {
	name := strings.TrimSpace(b.Title)
	if name == "" {
		// Без названия — имя исходного файла без расширения.
		name = strings.TrimSuffix(filepath.Base(b.Filename), filepath.Ext(b.Filename))
	}
	if name == "" {
		name = "book"
	}
	return name
}

// handleBookCover отдаёт обложку книги (ленивое извлечение из файла + кэш).
// Если обложки нет, возвращается штатная заглушка с кодом 200 — это избавляет
// браузер от ошибок 404 в консоли и не требует лишнего запроса через onerror.
func (s *Server) handleBookCover(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil {
		http.NotFound(w, r)
		return
	}
	id := atoi64(r.PathValue("id"))
	var cover store.Cover
	var err error
	if r.URL.Query().Get("size") == "thumb" {
		cover, err = st.BookThumbnail(r.Context(), id)
	} else {
		cover, err = st.BookCover(r.Context(), id)
	}
	if err != nil || len(cover.Data) == 0 {
		serveNoCoverPlaceholder(w, r)
		return
	}
	w.Header().Set("Content-Type", cover.ContentType)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(cover.Data)
}

// serveNoCoverPlaceholder отдаёт встроенную картинку-заглушку для книг без обложки.
func serveNoCoverPlaceholder(w http.ResponseWriter, r *http.Request) {
	a, ok := assets.files["/static/img/eopds_nocover.webp"]
	if !ok || len(a.data) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "image/webp")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(a.data)
}

// handleBookShelfAdd — добавить/убрать книгу с полки из карточки книги.
// POST /library/book/{id}/shelf (action=add|remove, next=...).
func (s *Server) handleBookShelfAdd(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	u := currentUser(r)
	if st == nil || u == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	id := atoi64(r.PathValue("id"))
	if _, err := st.GetBook(r.Context(), id); err != nil {
		http.NotFound(w, r)
		return
	}
	action := r.PostFormValue("action")
	var err error
	if action == "remove" {
		err = st.RemoveFromShelf(r.Context(), u.ID, id)
	} else {
		err = st.AddToShelf(r.Context(), u.ID, id)
	}
	if err != nil {
		s.log.Error("library: shelf action", "id", id, "action", action, "err", err)
	}
	back := "/library/book/" + itoa64(id)
	if next := strings.TrimSpace(r.PostFormValue("next")); strings.HasPrefix(next, "/") && !strings.HasPrefix(next, "//") {
		back = next
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}
