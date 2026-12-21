package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/iAHTOH/eopds/internal/media/bookformat"
	"github.com/iAHTOH/eopds/internal/store"
)

// Every source and page request checks the same rights as a download.
func (s *Server) readerFile(w http.ResponseWriter, r *http.Request, kinds ...string) (store.BookSource, bool) {
	st := s.getStore()
	if st == nil {
		http.NotFound(w, r)
		return store.BookSource{}, false
	}
	id := atoi64(r.PathValue("id"))
	book, err := st.GetBook(r.Context(), id)
	if err != nil || !slices.Contains(kinds, readerKind(book.Format)) {
		http.NotFound(w, r)
		return store.BookSource{}, false
	}
	if !mayDownloadBook(currentUser(r), book) {
		s.denyRestrictedBooks(w, r)
		return store.BookSource{}, false
	}
	src, err := st.BookFile(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return store.BookSource{}, false
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	return src, true
}

// Direct PDF/EPUB files support HTTP Range. Compressed ZIP entries are streamed
// in one response; the browser can still decode individual pages or sections.
func (s *Server) handleReaderSource(w http.ResponseWriter, r *http.Request) {
	src, ok := s.readerFile(w, r, "pdf", "epub")
	if !ok {
		return
	}
	defer src.Reader.Close()
	w.Header().Set("Content-Type", src.ContentType)
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(src.Filename))
	if seeker, ok := src.Reader.(io.ReadSeeker); ok {
		var modified time.Time
		if f, ok := src.Reader.(*os.File); ok {
			if info, err := f.Stat(); err == nil {
				modified = info.ModTime()
			}
		}
		http.ServeContent(w, r, src.Filename, modified, seeker)
		return
	}
	if src.Size >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(src.Size, 10))
	}
	if r.Method == http.MethodHead {
		return
	}
	if _, err := io.Copy(w, src.Reader); err != nil {
		s.log.Debug("reader: source stream", "id", r.PathValue("id"), "err", err)
	}
}

func (s *Server) handleDjVuPages(w http.ResponseWriter, r *http.Request) {
	src, ok := s.readerFile(w, r, "djvu")
	if !ok {
		return
	}
	defer src.Reader.Close()
	pages, err := bookformat.DjVuPageCount(r.Context(), src.Reader, src.Size)
	if err != nil {
		s.log.Debug("reader: DjVu page count", "id", r.PathValue("id"), "err", err)
		http.Error(w, "document read error", http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		Pages int `json:"pages"`
	}{Pages: pages})
}

func (s *Server) handleDjVuPage(w http.ResponseWriter, r *http.Request) {
	page, err := strconv.Atoi(r.PathValue("page"))
	if err != nil || page < 1 {
		http.NotFound(w, r)
		return
	}
	src, ok := s.readerFile(w, r, "djvu")
	if !ok {
		return
	}
	defer src.Reader.Close()
	data, err := bookformat.DjVuPage(r.Context(), src.Reader, src.Size, page)
	if err != nil {
		s.log.Debug("reader: DjVu page", "id", r.PathValue("id"), "page", page, "err", err)
		http.Error(w, "document page error", http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	_, _ = w.Write(data)
}
