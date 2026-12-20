package web

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/iAHTOH/eopds/internal/store"
)

var genreCodePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func (s *Server) handleSaveGenre(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil || r.ParseForm() != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	code := strings.ToLower(strings.TrimSpace(r.PostFormValue("code")))
	g := store.Genre{
		ID: atoi64(r.PostFormValue("id")), Code: code, Group: r.PostFormValue("group"),
		TitleRU: strings.TrimSpace(r.PostFormValue("title_ru")), TitleEN: strings.TrimSpace(r.PostFormValue("title_en")),
	}
	var err error
	if r.PostFormValue("action") == "alias" {
		if code == "" || utf8.RuneCountInString(code) > 254 || g.ID <= 0 {
			err = store.ErrNotFound
		} else {
			err = st.AddGenreAlias(r.Context(), code, g.ID)
		}
	} else if (g.ID == 0 && !genreCodePattern.MatchString(code)) ||
		g.TitleRU == "" || utf8.RuneCountInString(g.TitleRU) > 100 || utf8.RuneCountInString(g.TitleEN) > 100 {
		err = store.ErrNotFound
	} else {
		err = st.SaveGenre(r.Context(), g)
	}
	switch {
	case err == nil:
		s.flash(w, r, "genres", "ok", "genres.saved")
	case errors.Is(err, store.ErrGenreConflict):
		s.flash(w, r, "genres", "err", "genres.conflict")
	case errors.Is(err, store.ErrNotFound):
		s.flash(w, r, "genres", "err", "genres.invalid")
	default:
		s.log.Warn("settings: save genre", "err", err)
		s.flash(w, r, "genres", "err", "genres.error")
	}
	s.redirect(w, r, "/settings?sec=genres")
}

func (s *Server) handleSaveBookGenres(w http.ResponseWriter, r *http.Request) {
	jsonResponse := r.Header.Get("Accept") == "application/json"
	st := s.getStore()
	if st == nil || r.ParseForm() != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	bookID := atoi64(r.PathValue("id"))
	values := r.PostForm["genre"]
	if len(values) > 254 {
		http.Error(w, "too many genres", http.StatusBadRequest)
		return
	}
	ids := make([]int64, 0, len(values))
	for _, value := range values {
		id := atoi64(value)
		if id <= 0 {
			http.Error(w, "bad genre", http.StatusBadRequest)
			return
		}
		ids = append(ids, id)
	}
	if err := st.SetBookGenres(r.Context(), bookID, ids); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		s.log.Warn("library: save book genres", "book", bookID, "err", err)
		if jsonResponse {
			http.Error(w, "could not save genres", http.StatusInternalServerError)
			return
		}
		s.flash(w, r, "book", "err", "genres.error")
		s.redirect(w, r, "/library/book/"+strconv.FormatInt(bookID, 10)+"?edit_genres=1#genres")
		return
	}
	if jsonResponse {
		book, err := st.GetBook(r.Context(), bookID)
		if err != nil {
			s.log.Warn("library: read saved genres", "book", bookID, "err", err)
			http.Error(w, "could not read genres", http.StatusInternalServerError)
			return
		}
		type genreLabel struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		lang := resolveLangFor(r, currentUser(r))
		genres := make([]genreLabel, 0, len(book.Genres))
		for _, g := range book.Genres {
			genres = append(genres, genreLabel{ID: strconv.FormatInt(g.ID, 10), Name: g.Name(lang)})
		}
		writeJSON(w, http.StatusOK, genres)
		return
	}
	s.flash(w, r, "book", "ok", "genres.saved")
	s.redirect(w, r, "/library/book/"+strconv.FormatInt(bookID, 10))
}
