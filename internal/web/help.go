package web

import (
	"bytes"
	"fmt"
	"html"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"

	"github.com/iAHTOH/eopds/docs"
	"github.com/iAHTOH/eopds/internal/help"
	"github.com/iAHTOH/eopds/internal/platform/version"
)

// guide возвращает загруженное руководство (один раз на процесс).
func (s *Server) guide() *help.Book {
	s.helpOnce.Do(func() {
		book, err := help.Load(docs.FS, version.String())
		if err != nil {
			s.log.Error("help: руководство не загружено", "err", err)
			return
		}
		s.helpBook = book
	})
	return s.helpBook
}

// handleHelpIndex отдаёт карточку руководства и список глав.
// GET /help
func (s *Server) handleHelpIndex(w http.ResponseWriter, r *http.Request) {
	book := s.guide()
	if book == nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	data := s.libData(r, "catalogs")
	data["Nav"] = "library"
	data["Book"] = book
	data["Groups"] = book.Groups
	data["PageTitle"] = s.i18n.Translator(resolveLangFor(r, currentUser(r)))("help.menu")
	if len(book.Order) > 0 {
		data["First"] = book.Order[0]
	}
	s.render(w, r, "help", data)
}

// handleHelpPage отдаёт главу руководства.
// GET /help/{path...}
func (s *Server) handleHelpPage(w http.ResponseWriter, r *http.Request) {
	book := s.guide()
	if book == nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	slug := strings.Trim(strings.TrimPrefix(r.URL.Path, "/help"), "/")
	data := s.libData(r, "catalogs")
	data["Nav"] = "library"
	data["Book"] = book
	tr := s.i18n.Translator(resolveLangFor(r, currentUser(r)))
	if page, ok := book.Pages[slug]; ok {
		data["Page"] = page
		data["SourceURL"] = "https://github.com/iAHTOH/eopds/blob/dev/docs/" + page.File
		data["PageTitle"] = page.Title
	} else {
		data["NotFound"] = true
		data["PageTitle"] = tr("help.not_found")
		w.WriteHeader(http.StatusNotFound)
	}
	s.render(w, r, "help_page", data)
}

// handleHelpDoc перенаправляет старый адрес /doc на /help.
func (s *Server) handleHelpDoc(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/help", http.StatusMovedPermanently)
}

// handleHelpImg отдаёт картинки руководства из встроенных файлов.
// GET /help/img/{path...}
func (s *Server) handleHelpImg(w http.ResponseWriter, r *http.Request) {
	rel := strings.TrimPrefix(r.URL.Path, "/help/")
	if rel == "" || strings.Contains(rel, "..") {
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(docs.FS, rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if ct := mime.TypeByExtension(path.Ext(rel)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Write(data)
}

// handleHelpCover рисует обложку главы (или руководства) в SVG.
// GET /help/cover/{path...} — путь оканчивается на .svg
func (s *Server) handleHelpCover(w http.ResponseWriter, r *http.Request) {
	book := s.guide()
	if book == nil {
		http.NotFound(w, r)
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, "/help/cover/")
	slug := strings.TrimSuffix(rel, ".svg")
	var svg []byte
	switch {
	case slug == "book" || slug == "":
		svg = bookCoverSVG(book)
	default:
		page, ok := book.Pages[slug]
		if !ok {
			http.NotFound(w, r)
			return
		}
		svg = chapterCoverSVG(book, page)
	}
	w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Write(svg)
}

// groupColor — цвет полосы группы на обложке.
func groupColor(book *help.Book, group string) string {
	palette := []string{"#f15a23", "#3d8bfd", "#2f9e6e", "#8a6fd1", "#c9a227"}
	for i, g := range book.Groups {
		if g.Title == group {
			return palette[i%len(palette)]
		}
	}
	return palette[0]
}

// chapterCoverSVG — обложка главы: тёмный фон, полоса группы, название.
func chapterCoverSVG(book *help.Book, p *help.Page) []byte {
	return renderCover(p.Title, groupColor(book, p.Group), book.Version)
}

// bookCoverSVG — обложка всего руководства.
func bookCoverSVG(book *help.Book) []byte {
	return renderCover("Руководство EOPDS", "#f15a23", book.Version)
}

// renderCover рисует обложку 400x600: полоса группы, название и версия.
func renderCover(title, accent, ver string) []byte {
	lines := wrapCoverTitle(title, 13)
	if len(lines) > 4 {
		lines = lines[:4]
	}
	var b bytes.Buffer
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 400 600" width="400" height="600">`)
	b.WriteString(`<rect width="400" height="600" fill="#17110e"/>`)
	b.WriteString(`<rect width="400" height="14" fill="` + accent + `"/>`)
	b.WriteString(`<rect x="34" y="86" width="60" height="4" fill="` + accent + `"/>`)
	y := 170
	for _, ln := range lines {
		fmt.Fprintf(&b, `<text x="34" y="%d" font-family="Segoe UI,Arial,sans-serif" font-size="34" font-weight="700" fill="#f7f1ea">%s</text>`,
			y, html.EscapeString(ln))
		y += 46
	}
	b.WriteString(`<text x="34" y="556" font-family="Segoe UI,Arial,sans-serif" font-size="18" fill="#9b8b7f">EOPDS</text>`)
	if ver != "" {
		fmt.Fprintf(&b, `<text x="366" y="556" text-anchor="end" font-family="Segoe UI,Arial,sans-serif" font-size="18" fill="#9b8b7f">%s</text>`,
			html.EscapeString(ver))
	}
	b.WriteString(`</svg>`)
	return b.Bytes()
}

// wrapCoverTitle переносит название обложки по словам в пределах width рун.
func wrapCoverTitle(s string, width int) []string {
	var lines []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			lines = append(lines, string(cur))
			cur = nil
		}
	}
	for _, word := range strings.Fields(s) {
		wr := []rune(word)
		if len(cur) == 0 {
			cur = wr
			continue
		}
		if len(cur)+1+len(wr) <= width {
			cur = append(append(cur, ' '), wr...)
			continue
		}
		flush()
		if len(wr) > width {
			// Длинное слово режем по ширине строки, чтобы не вылезти за обложку.
			for len(wr) > width {
				lines = append(lines, string(wr[:width]))
				wr = wr[width:]
			}
		}
		cur = wr
	}
	flush()
	if len(lines) > 0 {
		lines[0] = truncateRunes(lines[0], width)
	}
	return lines
}

// truncateRunes обрезает строку до n рун.
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
