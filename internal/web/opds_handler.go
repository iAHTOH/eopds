package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/iAHTOH/eopds/internal/media/bookformat"
	"github.com/iAHTOH/eopds/internal/service/discovery/opds"
	"github.com/iAHTOH/eopds/internal/store"
)

const opdsPageSize = 50

// opdsKind определяет формат ответа: 1.2 (Atom) или 2.0 (JSON).
// Правила: явный ?format=json|atom; заголовок Accept с application/opds+json → 2.0;
// иначе 1.2 (Atom, по умолчанию — его понимают все читалки).
func opdsWantJSON(r *http.Request) bool {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format"))) {
	case "json", "opds2", "2":
		return true
	case "atom", "xml", "opds1", "1":
		return false
	}
	accept := r.Header.Get("Accept")
	if strings.Contains(accept, "application/opds+json") {
		// Если клиент явно просит только JSON — JSON; иначе Atom имеет приоритет
		// для совместимости. Здесь: JSON только если Atom не запрошен.
		if !strings.Contains(accept, "atom+xml") {
			return true
		}
	}
	return false
}

// setOPDSHeaders выставляет Content-Type и добавляет альтернативную ссылку
// на другой формат (через Link-заголовок HTTP), чтобы клиенты могли найти оба.
func opdsContentType(f opds.Feed, wantJSON bool) string {
	if wantJSON {
		return opds.TypeOPDS2
	}
	if f.Kind == "navigation" {
		return opds.TypeNavigation
	}
	return opds.TypeAcquisition
}

func (s *Server) writeOPDS(w http.ResponseWriter, r *http.Request, f opds.Feed) {
	wantJSON := opdsWantJSON(r)
	w.Header().Set("Content-Type", opdsContentType(f, wantJSON)+"; charset=utf-8")
	// Ответ зависит от Accept (формат) и профиля пользователя (права на
	// ограниченные книги, предпочитаемый формат) — запрещаем общий кэш.
	w.Header().Set("Cache-Control", "private, no-cache, no-store, max-age=0")
	w.Header().Set("Vary", "Accept, Authorization, Cookie")
	if wantJSON {
		if err := opds.JSON(w, f); err != nil {
			s.log.Error("opds: json encode", "err", err)
		}
		return
	}
	if err := opds.Atom(w, f); err != nil {
		s.log.Error("opds: atom encode", "err", err)
	}
}

func nowRFC() string { return time.Now().UTC().Format(time.RFC3339) }

type opdsDownloadFormat struct {
	Format string
	Label  string
	MIME   string
}

var opdsDownloadFormats = []opdsDownloadFormat{
	{Format: "fb2", Label: "FB2", MIME: "application/x-fictionbook+xml"},
	{Format: "fb2+zip", Label: "FB2 + ZIP", MIME: "application/zip"},
	{Format: "epub", Label: "EPUB 3", MIME: "application/epub+zip"},
	{Format: "epub2", Label: "EPUB 2", MIME: "application/epub+zip"},
	{Format: "kepub", Label: "Kobo EPUB", MIME: "application/epub+zip"},
}

func acquisitionLink(base string, format opdsDownloadFormat) opds.Link {
	return opds.Link{
		Rel:   opds.RelAcquisition,
		Href:  base + "?fmt=" + url.QueryEscape(format.Format),
		Type:  format.MIME,
		Title: format.Label,
	}
}

func bookAcquisitions(base, source, preference string) []opds.Link {
	original := opdsDownloadFormat{Format: source, Label: strings.ToUpper(source), MIME: mimeForFormat(source)}
	if !strings.EqualFold(source, "fb2") {
		return []opds.Link{acquisitionLink(base, original)}
	}
	for _, format := range opdsDownloadFormats {
		if format.Format == preference {
			return []opds.Link{acquisitionLink(base, format)}
		}
	}
	// Preserve the menu offered to existing readers without a preference.
	return []opds.Link{
		acquisitionLink(base, original),
		acquisitionLink(base, opdsDownloadFormat{Format: "fb2+zip", Label: "FB2 (zip)", MIME: "application/zip"}),
		acquisitionLink(base, opdsDownloadFormat{Format: "epub", Label: "EPUB", MIME: "application/epub+zip"}),
	}
}

func bookEntry(b store.LibraryBook, preference string) opds.Entry {
	id := "urn:eopds:book:" + strconv.FormatInt(b.ID, 10)
	e := opds.Entry{
		ID:      id,
		Title:   b.Title,
		Updated: nowRFC(),
		Summary: strings.TrimSpace(b.Annotation),
	}
	for _, a := range b.Authors {
		e.Authors = append(e.Authors, opds.Author{Name: a.Name})
	}
	if len(e.Authors) == 0 {
		e.Authors = append(e.Authors, opds.Author{Name: "Неизвестный автор"})
	}
	// Обложка.
	e.Links = append(e.Links,
		opds.Link{Rel: opds.RelImage, Href: "/library/book/" + strconv.FormatInt(b.ID, 10) + "/cover", Type: "image/jpeg"},
		opds.Link{Rel: opds.RelThumbnail, Href: "/library/book/" + strconv.FormatInt(b.ID, 10) + "/cover", Type: "image/jpeg"},
	)
	base := "/library/book/" + strconv.FormatInt(b.ID, 10) + "/download"
	e.Links = append(e.Links, bookAcquisitions(base, b.Format, preference)...)
	for _, c := range b.Genres {
		e.Categories = append(e.Categories, opds.Category{Term: c.Code, Label: c.Code})
	}
	return e
}

func mimeForFormat(format string) string { return bookformat.MIME(format) }

func navEntry(title, href, summary string) opds.Entry {
	return opds.Entry{
		ID:      "urn:eopds:nav:" + href,
		Title:   title,
		Updated: nowRFC(),
		Summary: summary,
		Links:   []opds.Link{{Rel: opds.RelSubsection, Href: href, Type: opds.TypeNavigation, Title: title}},
	}
}

func (s *Server) handleOPDSRoot(w http.ResponseWriter, r *http.Request) {
	feed := opds.Feed{
		ID:      "urn:eopds:root",
		Title:   "Easy OPDS — Каталог",
		Updated: nowRFC(),
		Kind:    "navigation",
		Start:   "/opds",
		Search:  "/opds/search.xml",
		Self:    opds.Link{Rel: opds.RelSelf, Href: "/opds", Type: opds.TypeNavigation},
	}
	feed.Entries = []opds.Entry{
		navEntry(s.i18n.Translator(resolveLang(r))("cat.catalogs"), "/opds/catalogs", ""),
		navEntry("Новые поступления", "/opds/new", "Последние добавленные книги"),
		navEntry("Все книги", "/opds/books", "Каталог всех книг"),
		navEntry("Авторы", "/opds/authors", "Книги по авторам"),
		navEntry("Серии", "/opds/series", "Книги по сериям"),
		navEntry("Жанры", "/opds/genres", "Книги по жанрам"),
	}
	s.writeOPDS(w, r, feed)
}

// opdsBookPage ограничивает выборку до COUNT и LIMIT. Перед формированием
// ссылок opdsEntriesFor дополнительно проверяет доступ к каждой книге.
func opdsBookPage(r *http.Request, st store.Store, f store.BooksFilter, page int) (store.LibraryPage, error) {
	u := currentUser(r)
	if u == nil {
		return store.LibraryPage{}, nil
	}
	f.ExcludeRestricted = !canOpenRestricted(u)
	return st.ListBooks(r.Context(), f, page, opdsPageSize)
}

// handleOPDSNew — новые поступления (id DESC).
func (s *Server) handleOPDSNew(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil {
		http.NotFound(w, r)
		return
	}
	page := pageParam(r)
	pg, err := opdsBookPage(r, st, store.BooksFilter{NewestFirst: true}, page)
	if err != nil {
		s.log.Error("opds: new", "err", err)
	}
	feed := opds.Feed{
		ID:      "urn:eopds:new",
		Title:   "Новые поступления",
		Updated: nowRFC(),
		Kind:    "acquisition",
		Start:   "/opds",
		Self:    opds.Link{Rel: opds.RelSelf, Href: withPage(r, page), Type: opds.TypeAcquisition},
	}
	feed.Entries = opdsEntriesFor(pg.Items, currentUser(r))
	feed.Next = pgNext(r, pg)
	feed.Prev = pgPrev(r, pg)
	s.writeOPDS(w, r, feed)
}

// handleOPDSBooks — все книги (по алфавиту), с фильтрами author/series/genre.
func (s *Server) handleOPDSBooks(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil {
		http.NotFound(w, r)
		return
	}
	page := pageParam(r)
	f := store.BooksFilter{
		AuthorID: atoi64(r.URL.Query().Get("author")),
		SeriesID: atoi64(r.URL.Query().Get("series")),
		GenreID:  atoi64(r.URL.Query().Get("genre")),
	}
	pg, err := opdsBookPage(r, st, f, page)
	if err != nil {
		s.log.Error("opds: books", "err", err)
	}
	feed := opds.Feed{
		ID:      "urn:eopds:books",
		Title:   "Все книги",
		Updated: nowRFC(),
		Kind:    "acquisition",
		Start:   "/opds",
		Self:    opds.Link{Rel: opds.RelSelf, Href: withPage(r, page), Type: opds.TypeAcquisition},
	}
	feed.Entries = opdsEntriesFor(pg.Items, currentUser(r))
	feed.Next = pgNext(r, pg)
	feed.Prev = pgPrev(r, pg)
	s.writeOPDS(w, r, feed)
}

func (s *Server) handleOPDSSearch(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil {
		http.NotFound(w, r)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	// opensearch формат: searchTerms.
	if q == "" {
		q = strings.TrimSpace(r.URL.Query().Get("searchTerms"))
	}
	page := pageParam(r)
	feed := opds.Feed{
		ID:      "urn:eopds:search",
		Title:   "Поиск: " + q,
		Updated: nowRFC(),
		Kind:    "acquisition",
		Start:   "/opds",
		Self:    opds.Link{Rel: opds.RelSelf, Href: withPage(r, page), Type: opds.TypeAcquisition},
	}
	if q != "" {
		pg, err := opdsBookPage(r, st, store.BooksFilter{TitleContains: q}, page)
		if err != nil {
			s.log.Error("opds: search", "err", err)
		}
		feed.Entries = opdsEntriesFor(pg.Items, currentUser(r))
		feed.Next = pgNext(r, pg)
		feed.Prev = pgPrev(r, pg)
	}
	s.writeOPDS(w, r, feed)
}

func (s *Server) handleOPDSAuthors(w http.ResponseWriter, r *http.Request) {
	s.opdsEntities(w, r, "authors")
}

func (s *Server) handleOPDSSeries(w http.ResponseWriter, r *http.Request) {
	s.opdsEntities(w, r, "series")
}

func (s *Server) handleOPDSGenres(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil {
		http.NotFound(w, r)
		return
	}
	groups, err := st.GenreCatalogue(r.Context(), false)
	if err != nil {
		s.log.Error("opds: genres", "err", err)
		http.Error(w, "catalog unavailable", http.StatusInternalServerError)
		return
	}
	const base = "/opds/genres"
	selected := r.URL.Query().Get("group")
	feed := opds.Feed{
		ID: "urn:eopds:genres", Title: "Жанры", Updated: nowRFC(), Kind: "navigation", Start: "/opds",
		Self: opds.Link{Rel: opds.RelSelf, Href: base, Type: opds.TypeNavigation},
	}
	for _, group := range groups {
		href := base + "?group=" + url.QueryEscape(group.Code)
		if selected == "" {
			feed.Entries = append(feed.Entries, navEntry(group.Name("ru"), href, ""))
		} else if selected == group.Code {
			feed.ID += ":" + group.Code
			feed.Title, feed.Self.Href = group.Name("ru"), href
			for _, g := range group.Genres {
				label := fmt.Sprintf("%s (%d)", g.Name("ru"), g.Count)
				feed.Entries = append(feed.Entries, navEntry(label, fmt.Sprintf("/opds/books?genre=%d", g.ID), ""))
			}
			break
		}
	}
	s.writeOPDS(w, r, feed)
}

func (s *Server) opdsEntities(w http.ResponseWriter, r *http.Request, kind string) {
	st := s.getStore()
	if st == nil {
		http.NotFound(w, r)
		return
	}
	page := pageParam(r)
	prefix := r.URL.Query().Get("prefix")
	var (
		items []store.NamedItem
		total int64
		err   error
	)
	filterParam := ""
	switch kind {
	case "authors":
		items, total, err = st.ListAuthors(r.Context(), prefix, page, opdsPageSize)
		filterParam = "author"
	case "series":
		items, total, err = st.ListSeries(r.Context(), prefix, page, opdsPageSize)
		filterParam = "series"
	}
	if err != nil {
		s.log.Error("opds: entities", "kind", kind, "err", err)
	}

	title := map[string]string{"authors": "Авторы", "series": "Серии"}[kind]
	feed := opds.Feed{
		ID:      "urn:eopds:" + kind,
		Title:   title,
		Updated: nowRFC(),
		Kind:    "navigation",
		Start:   "/opds",
		Self:    opds.Link{Rel: opds.RelSelf, Href: withPage(r, page), Type: opds.TypeNavigation},
	}
	for _, it := range items {
		href := fmt.Sprintf("/opds/books?%s=%d", filterParam, it.ID)
		feed.Entries = append(feed.Entries, navEntry(
			fmt.Sprintf("%s (%d)", it.Title, it.Count), href, ""))
	}
	pages := int((total + int64(opdsPageSize) - 1) / int64(opdsPageSize))
	pg := store.LibraryPage{Page: page, Pages: pages}
	feed.Next, feed.Prev = pgNext(r, pg), pgPrev(r, pg)
	s.writeOPDS(w, r, feed)
}

// handleOPDSSearchDescription — OpenSearch описание (rel=search).
func (s *Server) handleOPDSSearchDescription(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", opds.TypeSearch+"; charset=utf-8")
	fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?>
<OpenSearchDescription xmlns="http://a9.com/-/spec/opensearch/1.1/">
  <ShortName>Easy OPDS</ShortName>
  <Description>Поиск книг по названию</Description>
  <InputEncoding>UTF-8</InputEncoding>
  <OutputEncoding>UTF-8</OutputEncoding>
  <Url type="application/atom+xml" template="/opds/search?q={searchTerms}"/>
</OpenSearchDescription>`)
}

func booksToEntries(items []store.LibraryBook, preference string) []opds.Entry {
	out := make([]opds.Entry, 0, len(items))
	for _, b := range items {
		out = append(out, bookEntry(b, preference))
	}
	return out
}

// opdsEntriesFor формирует выдачу OPDS только из книг, доступных
// пользователю: книги с флагом restricted не попадают в OPDS-ленты (и их
// ссылки на скачивание не выдаются) пользователям без соответствующего права.
func opdsEntriesFor(items []store.LibraryBook, u *store.User) []opds.Entry {
	preference := ""
	if u != nil {
		preference = u.OPDSFormat
	}
	visible := make([]store.LibraryBook, 0, len(items))
	for _, b := range items {
		if mayDownloadBook(u, b) {
			visible = append(visible, b)
		}
	}
	return booksToEntries(visible, preference)
}

// pgNext/pgPrev — ссылки пагинации feed (сохраняя имеющиеся query-параметры).
func pgNext(r *http.Request, pg store.LibraryPage) string {
	if pg.Page < pg.Pages {
		return withPage(r, pg.Page+1)
	}
	return ""
}

func pgPrev(r *http.Request, pg store.LibraryPage) string {
	if pg.Page > 1 {
		return withPage(r, pg.Page-1)
	}
	return ""
}

// withPage — URL текущего feed с номером страницы (сохраняя прочие параметры).
func withPage(r *http.Request, page int) string {
	q := r.URL.Query()
	q.Set("page", strconv.Itoa(page))
	return r.URL.Path + "?" + q.Encode()
}
