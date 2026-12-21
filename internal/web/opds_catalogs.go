package web

import (
	"net/http"
	"strconv"

	"github.com/iAHTOH/eopds/internal/service/discovery/opds"
	"github.com/iAHTOH/eopds/internal/store"
)

func catalogName(cat store.Catalog, tr func(string) string) string {
	if cat.Name == "." {
		return tr("lib.root")
	}
	return cat.Name
}

func catalogOPDSEntry(cat store.Catalog, tr func(string) string) opds.Entry {
	entry := navEntry(catalogName(cat, tr), "/opds/catalog/"+strconv.FormatInt(cat.ID, 10), "")
	if cat.Children == 0 {
		entry.Links[0].Type = opds.TypeAcquisition
	}
	return entry
}

func (s *Server) handleOPDSCatalogs(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil {
		http.NotFound(w, r)
		return
	}
	cats, err := st.ListRootCatalogs(r.Context())
	if err != nil {
		s.log.Error("opds: catalogs", "err", err)
		http.Error(w, "catalog error", http.StatusInternalServerError)
		return
	}
	tr := s.i18n.Translator(resolveLang(r))
	entries := make([]opds.Entry, 0, len(cats))
	for _, cat := range cats {
		entries = append(entries, catalogOPDSEntry(cat, tr))
	}
	s.writeCatalogNavigation(w, r, tr("cat.catalogs"), entries)
}

func (s *Server) handleOPDSCatalog(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil {
		http.NotFound(w, r)
		return
	}
	id := atoi64(r.PathValue("id"))
	cat, err := st.GetCatalog(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	tr := s.i18n.Translator(resolveLang(r))
	if cat.Children == 0 {
		s.writeCatalogBooks(w, r, st, cat, tr)
		return
	}
	children, err := st.ListChildCatalogs(r.Context(), id)
	if err != nil {
		s.log.Error("opds: child catalogs", "err", err)
		http.Error(w, "catalog error", http.StatusInternalServerError)
		return
	}
	entries := make([]opds.Entry, 0, len(children)+1)
	if cat.Books > 0 {
		entry := navEntry(tr("cat.books"), "/opds/catalog/"+strconv.FormatInt(id, 10)+"/books", "")
		entry.Links[0].Type = opds.TypeAcquisition
		entries = append(entries, entry)
	}
	for _, child := range children {
		entries = append(entries, catalogOPDSEntry(child, tr))
	}
	s.writeCatalogNavigation(w, r, catalogName(cat, tr), entries)
}

func (s *Server) handleOPDSCatalogBooks(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil {
		http.NotFound(w, r)
		return
	}
	cat, err := st.GetCatalog(r.Context(), atoi64(r.PathValue("id")))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.writeCatalogBooks(w, r, st, cat, s.i18n.Translator(resolveLang(r)))
}

func (s *Server) writeCatalogNavigation(w http.ResponseWriter, r *http.Request, title string, entries []opds.Entry) {
	page := pageParam(r)
	pages := (len(entries) + opdsPageSize - 1) / opdsPageSize
	start, end := len(entries), len(entries)
	if page <= pages {
		start = (page - 1) * opdsPageSize
		end = min(start+opdsPageSize, len(entries))
	}
	feed := opds.Feed{
		ID: "urn:eopds:catalog:" + r.URL.Path, Title: title, Updated: nowRFC(),
		Kind: "navigation", Start: "/opds",
		Self:    opds.Link{Rel: opds.RelSelf, Href: withPage(r, page), Type: opds.TypeNavigation},
		Entries: entries[start:end],
	}
	pg := store.LibraryPage{Page: page, Pages: pages}
	feed.Next, feed.Prev = pgNext(r, pg), pgPrev(r, pg)
	s.writeOPDS(w, r, feed)
}

func (s *Server) writeCatalogBooks(w http.ResponseWriter, r *http.Request, st store.Store, cat store.Catalog, tr func(string) string) {
	page := pageParam(r)
	pg, err := st.ListBooksInCatalog(r.Context(), cat.ID, page, opdsPageSize)
	if err != nil {
		s.log.Error("opds: catalog books", "err", err)
		http.Error(w, "catalog error", http.StatusInternalServerError)
		return
	}
	feed := opds.Feed{
		ID: "urn:eopds:catalog:" + r.URL.Path, Title: catalogName(cat, tr), Updated: nowRFC(),
		Kind: "acquisition", Start: "/opds",
		Self:    opds.Link{Rel: opds.RelSelf, Href: withPage(r, page), Type: opds.TypeAcquisition},
		Entries: booksToEntries(pg.Items, currentUser(r).OPDSFormat),
	}
	feed.Next, feed.Prev = pgNext(r, pg), pgPrev(r, pg)
	s.writeOPDS(w, r, feed)
}
