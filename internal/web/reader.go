package web

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/iAHTOH/eopds/internal/media/fb2render"
)

// errTooLarge — исходный FB2 превысил допустимый размер для рендера.
var errTooLarge = errors.New("reader: source too large")

// maxReaderSource — предел размера исходного FB2, который готовы отрендерить
// целиком в память. 64 МиБ с запасом покрывает реальные книги коллекции
// (включая тексты с base64-иллюстрациями).
const maxReaderSource = 64 << 20

func readerKind(format string) string {
	format = strings.ToLower(format)
	switch format {
	case "fb2", "pdf", "epub":
		return format
	case "djvu", "djv":
		return "djvu"
	default:
		return ""
	}
}

func (s *Server) handleBookRead(w http.ResponseWriter, r *http.Request) {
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
	// Ограниченный доступ: онлайн-чтение — та же выдача файла, поэтому
	// подчиняется тому же правилу, что и скачивание.
	if !mayDownloadBook(currentUser(r), book) {
		s.denyRestrictedBooks(w, r)
		return
	}

	kind := readerKind(book.Format)
	if kind == "" {
		http.Redirect(w, r, "/library/book/"+strconv.FormatInt(id, 10), http.StatusSeeOther)
		return
	}

	data := s.libData(r, "books")
	data["MobileSearch"] = false
	data["ReaderMode"] = true
	data["ReaderKind"] = kind
	data["Book"] = book

	// Открытие читалки кладёт книгу на полку пользователя (как и скачивание)
	// и учитывается в популярности (downloads, format='read', уникально на пользователя).
	if u := currentUser(r); u != nil {
		if err := st.AddToShelf(r.Context(), u.ID, id); err != nil {
			s.log.Error("reader: add to shelf", "id", id, "err", err)
		}
	}
	s.recordRead(r, id)

	// Сохранённый прогресс чтения (последняя позиция).
	pos := ""
	if u := currentUser(r); u != nil {
		if p, err := st.ReadingProgress(r.Context(), u.ID, id); err == nil {
			pos = p
		}
	}
	data["StartPercent"] = parsePercent(pos)
	data["StartPosition"] = pos
	// Серверный голос доступен плееру, только если администратор его включил
	// и задал адрес сервера синтеза (см. «Настройки → Озвучка»).
	data["ServerVoice"] = serverVoiceEnabled(r, st)

	s.render(w, r, "reader", data)
}

// handleBookHTML отдаёт отрендеренное тело книги как HTML-фрагмент.
// Картинки встраиваются как data URI, поэтому фрагмент самодостаточен.
func (s *Server) handleBookHTML(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil {
		http.NotFound(w, r)
		return
	}
	id := atoi64(r.PathValue("id"))
	// HTML-фрагмент раскрывает текст книги целиком, поэтому правило доступа
	// то же, что для скачивания и читалки.
	book, err := st.GetBook(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !mayDownloadBook(currentUser(r), book) {
		s.denyRestrictedBooks(w, r)
		return
	}
	if readerKind(book.Format) != "fb2" {
		http.NotFound(w, r)
		return
	}
	src, err := st.BookFile(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer src.Reader.Close()

	body, err := readLimit(src.Reader, maxReaderSource)
	if err != nil {
		s.log.Error("reader: read source", "id", id, "err", err)
		http.Error(w, "read error", http.StatusInternalServerError)
		return
	}

	// Картинки встраиваются inline (data URI) — работаем без отдельного
	// эндпоинта и без зависимости от путей.
	res, err := fb2render.Render(strings.NewReader(body), fb2render.Options{WithNotes: true})
	if err != nil {
		s.log.Error("reader: render", "id", id, "err", err)
		http.Error(w, "render error", http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "private, max-age=0, must-revalidate")
	_, _ = w.Write([]byte(res.HTML))
}

// handleBookProgress сохраняет позицию чтения книги (bookmarks.position).
// Принимает form value "position" (например, "percent:12.5") или query.
func (s *Server) handleBookProgress(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil || currentUser(r) == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	id := atoi64(r.PathValue("id"))
	book, err := st.GetBook(r.Context(), id)
	if err != nil || readerKind(book.Format) == "" {
		http.NotFound(w, r)
		return
	}
	if !mayDownloadBook(currentUser(r), book) {
		s.denyRestrictedBooks(w, r)
		return
	}
	pos := strings.TrimSpace(r.FormValue("position"))
	if pos == "" {
		pos = strings.TrimSpace(r.URL.Query().Get("position"))
	}
	// EPUB positions are CFIs and can exceed the old 64-byte limit.
	if len(pos) > 4096 {
		http.Error(w, "invalid reading position", http.StatusBadRequest)
		return
	}
	u := currentUser(r)
	if err := st.SaveReadingProgress(r.Context(), u.ID, id, pos); err != nil {
		s.log.Error("reader: save progress", "id", id, "err", err)
		http.Error(w, "save error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// parsePercent извлекает долю прокрутки из строки позиции "percent:12.5".
// Возвращает 0 при отсутствии/ошибке.
func parsePercent(pos string) float64 {
	pos = strings.TrimSpace(pos)
	if !strings.HasPrefix(pos, "percent:") {
		return 0
	}
	v, err := strconv.ParseFloat(strings.TrimPrefix(pos, "percent:"), 64)
	if err != nil || v < 0 || v > 100 {
		return 0
	}
	return v
}

// readLimit читает из r не более limit байт; при превышении — errTooLarge.
func readLimit(r io.Reader, limit int64) (string, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(b)) > limit {
		return "", errTooLarge
	}
	return string(b), nil
}

// handleBookTOC отдаёт оглавление FB2 для панели читалки.
// GET /library/book/{id}/toc
func (s *Server) handleBookTOC(w http.ResponseWriter, r *http.Request) {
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
	if !mayDownloadBook(currentUser(r), book) {
		s.denyRestrictedBooks(w, r)
		return
	}
	type tocItem struct {
		ID    string `json:"id"`
		Title string `json:"title"`
		Level int    `json:"level"`
	}
	items := []tocItem{}
	if readerKind(book.Format) == "fb2" {
		src, err := st.BookFile(r.Context(), id)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer src.Reader.Close()
		body, err := readLimit(src.Reader, maxReaderSource)
		if err != nil {
			http.Error(w, "read error", http.StatusInternalServerError)
			return
		}
		res, err := fb2render.Render(strings.NewReader(body), fb2render.Options{WithNotes: true})
		if err != nil {
			http.Error(w, "render error", http.StatusUnprocessableEntity)
			return
		}
		for _, it := range res.TOC {
			items = append(items, tocItem{ID: it.ID, Title: it.Title, Level: it.Level})
		}
	}
	w.Header().Set("Cache-Control", "private, max-age=0, must-revalidate")
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// handleBookBookmarksList возвращает именные закладки пользователя по книге.
// GET /library/book/{id}/bookmarks
func (s *Server) handleBookBookmarksList(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	u := currentUser(r)
	if st == nil || u == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	id := atoi64(r.PathValue("id"))
	items, err := st.ListBookmarks(r.Context(), u.ID, id)
	if err != nil {
		s.log.Error("reader: list bookmarks", "book", id, "err", err)
		http.Error(w, "load error", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// handleBookBookmarkAdd создаёт именную закладку.
// POST /library/book/{id}/bookmarks (position, note)
func (s *Server) handleBookBookmarkAdd(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	u := currentUser(r)
	if st == nil || u == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	id := atoi64(r.PathValue("id"))
	if _, err := st.GetBook(r.Context(), id); err != nil {
		http.NotFound(w, r)
		return
	}
	pos := strings.TrimSpace(r.PostFormValue("position"))
	note := strings.TrimSpace(r.PostFormValue("note"))
	if len(pos) > 4096 {
		http.Error(w, "invalid position", http.StatusBadRequest)
		return
	}
	if rs := []rune(note); len(rs) > 200 {
		note = string(rs[:200])
	}
	if note == "" {
		http.Error(w, "empty note", http.StatusBadRequest)
		return
	}
	bmID, err := st.AddBookmark(r.Context(), u.ID, id, pos, note)
	if err != nil {
		s.log.Error("reader: add bookmark", "book", id, "err", err)
		http.Error(w, "save error", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": bmID, "position": pos, "note": note})
}

// handleBookBookmarkDelete удаляет именную закладку пользователя.
// POST /library/book/{id}/bookmarks/{bid}/delete
func (s *Server) handleBookBookmarkDelete(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	u := currentUser(r)
	if st == nil || u == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	id := atoi64(r.PathValue("id"))
	bid := atoi64(r.PathValue("bid"))
	if err := st.DeleteBookmark(r.Context(), u.ID, id, bid); err != nil {
		s.log.Error("reader: delete bookmark", "book", id, "bookmark", bid, "err", err)
		http.Error(w, "save error", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
