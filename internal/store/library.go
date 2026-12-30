package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/iAHTOH/eopds/internal/platform/config"
)

type AuthorRef struct {
	ID   int64
	Name string
}

type GenreRef struct {
	ID                     int64
	Code, TitleRU, TitleEN string
}

func (g GenreRef) Name(lang string) string {
	return localizedGenreName(lang, g.TitleRU, g.TitleEN, g.Code)
}

type SeriesRef struct {
	ID    int64
	Title string
	Seq   int
}

type LibraryBook struct {
	ID         int64
	Title      string
	Format     string
	SizeBytes  int64
	Lang       string
	DocDate    string
	Annotation string
	Path       string
	Filename   string
	// Restricted — доступ к файлу ограничен (книга изъята из публичного
	// каталога). Карточка видна всем, скачивание — по праву пользователя.
	Restricted bool
	// Translator — имя переводчика (из <document-info> файла FB2).
	Translator string
	// TranslatorLoaded — переводчик уже вычитан из файла (в т.ч. если его
	// нет: тогда Translator пуст). false означает "ещё не смотрели", и
	// вызывающая сторона может заполнить поле при первом открытии книги.
	TranslatorLoaded bool
	// AnnotationLoaded — аннотация уже вычитана из файла (в т.ч. если её нет:
	// тогда Annotation пуст). false — "ещё не смотрели". Нужен потому, что
	// пустая аннотация — законное значение: у книг из INPX-скана её нет,
	// и по пустой строке нельзя отличить "нет аннотации" от "не читали".
	AnnotationLoaded bool
	Authors          []AuthorRef
	Genres           []GenreRef
	Series           []SeriesRef
	// RatingAvg и RatingCount — агрегат оценок книги (заполняются в списках).
	RatingAvg   float64
	RatingCount int64
	// ReadPercent — процент чтения текущего пользователя (0..100),
	// OnShelf — книга лежит на его полке (заполняются web-слоем).
	ReadPercent  float64
	ReadPosition string
	OnShelf      bool
}

func cloneBook(book LibraryBook) LibraryBook {
	book.Authors = slices.Clone(book.Authors)
	book.Genres = slices.Clone(book.Genres)
	book.Series = slices.Clone(book.Series)
	return book
}

// AlphabetItem — элемент алфавитного указателя (первый символ + количество).
type AlphabetItem struct {
	Key   string // первый символ (или несколько, если задан префикс)
	Count int64
}

type LibraryPage struct {
	Items []LibraryBook
	Total int64
	Page  int
	Size  int
	Pages int
}

// bookCols задаёт порядок полей книги в списках.
const bookCols = "b.id, b.title, b.format, b.size_bytes, b.lang, b.docdate, b.annotation, b.path, b.filename, b.restricted"

type BooksFilter struct {
	// Letter — фильтр по началу search_title (пусто — без фильтра).
	Letter      string
	ExactLetter bool
	// TitleContains — буквальная подстрока названия.
	TitleContains string
	// CatalogID — книги непосредственно в каталоге (nil — все каталоги).
	CatalogID *int64
	// AuthorID — фильтр по автору (0 — без фильтра).
	AuthorID int64
	// SeriesID — фильтр по серии (0 — без фильтра).
	SeriesID int64
	// GenreID — фильтр по жанру (0 — без фильтра).
	GenreID int64
	// LangCode — фильтр по языку (0 — все; 1 кириллица, 2 латиница, 3 цифры, 9 прочее).
	LangCode int
	// AnyContains — поиск «Везде»: подстрока в названии, авторе или серии.
	AnyContains string
	// Sort — порядок списка: ""/title (по названию), date (новые сверху),
	// rating (по средней оценке). Новые книги по умолчанию — date.
	Sort string
	// Карточки в веб-каталоге видны всем, а в OPDS нужны только доступные файлы.
	ExcludeRestricted bool
	NewestFirst       bool
}

func (f BooksFilter) where(s *DBStore, args *[]any) string {
	var conds []string
	if f.ExcludeRestricted {
		conds = append(conds, "b.restricted = 0")
	}
	if f.CatalogID != nil {
		*args = append(*args, *f.CatalogID)
		conds = append(conds, "b.catalog_id = "+s.ph(len(*args)))
	}
	if f.LangCode != 0 {
		*args = append(*args, f.LangCode)
		conds = append(conds, "b.lang_code = "+s.ph(len(*args)))
	}
	if f.Letter != "" {
		filter := prefixFilter(f.Letter, f.ExactLetter)
		*args = append(*args, filter.value)
		conds = append(conds, filter.condition("b.search_title", s.ph(len(*args))))
	}
	if filter := nameContains(f.TitleContains); filter.value != "" {
		*args = append(*args, filter.value)
		conds = append(conds, filter.condition("b.search_title", s.ph(len(*args))))
	}
	if filter := nameContains(f.AnyContains); filter.value != "" {
		*args = append(*args, filter.value)
		titlePh := s.ph(len(*args))
		*args = append(*args, filter.value)
		authorPh := s.ph(len(*args))
		*args = append(*args, filter.value)
		seriesPh := s.ph(len(*args))
		conds = append(conds, "("+filter.condition("b.search_title", titlePh)+
			" OR EXISTS (SELECT 1 FROM book_authors ba JOIN authors a ON a.id=ba.author_id WHERE ba.book_id=b.id AND "+
			filter.condition("a.search_full_name", authorPh)+")"+
			" OR EXISTS (SELECT 1 FROM book_series bs JOIN series se ON se.id=bs.series_id WHERE bs.book_id=b.id AND "+
			filter.condition("se.search_title", seriesPh)+"))")
	}
	if f.AuthorID != 0 {
		*args = append(*args, f.AuthorID)
		conds = append(conds, "EXISTS (SELECT 1 FROM book_authors ba WHERE ba.book_id=b.id AND ba.author_id="+s.ph(len(*args))+")")
	}
	if f.SeriesID != 0 {
		*args = append(*args, f.SeriesID)
		conds = append(conds, "EXISTS (SELECT 1 FROM book_series bs WHERE bs.book_id=b.id AND bs.series_id="+s.ph(len(*args))+")")
	}
	if f.GenreID != 0 {
		*args = append(*args, f.GenreID)
		conds = append(conds, "EXISTS (SELECT 1 FROM book_genres bg WHERE bg.book_id=b.id AND bg.genre_id="+s.ph(len(*args))+")")
	}
	if len(conds) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(conds, " AND ")
}

// ListBooks возвращает страницу книг по фильтру с общим количеством.
// page начинается с 1; size ограничен (>=1, <=500).
func (s *DBStore) ListBooks(ctx context.Context, f BooksFilter, page, size int) (LibraryPage, error) {
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 50
	}
	if size > 500 {
		size = 500
	}
	var args []any
	where := f.where(s, &args)

	countQ := "SELECT COUNT(*) FROM books b" + where
	var total int64
	if err := s.db.QueryRowContext(ctx, countQ, args...).Scan(&total); err != nil {
		return LibraryPage{}, fmt.Errorf("store: books count: %w", err)
	}

	offset := (page - 1) * size
	// Плейсхолдеры: сначала WHERE-аргументы, затем LIMIT/OFFSET.
	limitPh := s.ph(len(args) + 1)
	offsetPh := s.ph(len(args) + 2)
	listArgs := append(append([]any{}, args...), size, offset)
	order := "b.search_title, b.id"
	switch f.Sort {
	case "date":
		order = "b.id DESC, b.search_title"
	case "rating":
		order = "(SELECT AVG(r.score) FROM book_ratings r WHERE r.book_id=b.id) DESC NULLS LAST, b.search_title, b.id"
	case "title":
		order = "b.search_title, b.id"
	default:
		if f.NewestFirst {
			order = "b.id DESC"
		}
	}
	listQ := "SELECT " + bookCols + " " +
		"FROM books b" + where +
		" ORDER BY " + order + " LIMIT " + limitPh + " OFFSET " + offsetPh

	rows, err := s.db.QueryContext(ctx, listQ, listArgs...)
	if err != nil {
		return LibraryPage{}, fmt.Errorf("store: books list: %w", err)
	}
	items, err := s.readBookList(ctx, rows)
	if err != nil {
		return LibraryPage{}, err
	}

	pages := int((total + int64(size) - 1) / int64(size))
	return LibraryPage{Items: items, Total: total, Page: page, Size: size, Pages: pages}, nil
}

// readBookList считывает bookCols и дозагружает связи для списка книг.
func (s *DBStore) readBookList(ctx context.Context, rows *sql.Rows) ([]LibraryBook, error) {
	defer rows.Close()
	var items []LibraryBook
	for rows.Next() {
		var b LibraryBook
		var restricted int
		if err := rows.Scan(&b.ID, &b.Title, &b.Format, &b.SizeBytes, &b.Lang, &b.DocDate,
			&b.Annotation, &b.Path, &b.Filename, &restricted); err != nil {
			return nil, fmt.Errorf("store: scan book list: %w", err)
		}
		b.Restricted = restricted != 0
		items = append(items, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.fillBookRelations(ctx, items); err != nil {
		return nil, err
	}
	if err := s.fillBookRatings(ctx, items); err != nil {
		return nil, err
	}
	return items, nil
}

// fillBookRatings одним запросом подставляет среднюю оценку и число оценок
// для книг списка (для рейтинга в каталоге и сортировки).
func (s *DBStore) fillBookRatings(ctx context.Context, items []LibraryBook) error {
	if len(items) == 0 {
		return nil
	}
	done := make([]bool, len(items))
	ids := make([]any, 0, len(items))
	idx := make(map[int64]int, len(items))
	for i := range items {
		if _, seen := idx[items[i].ID]; seen {
			continue
		}
		idx[items[i].ID] = i
		ids = append(ids, items[i].ID)
	}
	q := "SELECT book_id, COUNT(*), AVG(score) FROM book_ratings WHERE book_id IN (" +
		s.inList(len(ids)) + ") GROUP BY book_id"
	rows, err := s.db.QueryContext(ctx, q, ids...)
	if err != nil {
		return fmt.Errorf("store: book ratings: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var bookID, count int64
		var avg sql.NullFloat64
		if err := rows.Scan(&bookID, &count, &avg); err != nil {
			return err
		}
		i, ok := idx[bookID]
		if !ok || done[i] {
			continue
		}
		done[i] = true
		items[i].RatingCount = count
		if avg.Valid {
			items[i].RatingAvg = avg.Float64 / 2.0
		}
	}
	return rows.Err()
}

func (s *DBStore) fillBookRelations(ctx context.Context, items []LibraryBook) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]any, len(items))
	idx := make(map[int64]int, len(items))
	for i := range items {
		ids[i] = items[i].ID
		idx[items[i].ID] = i
	}
	placeholders := s.inList(len(ids))

	// Авторы.
	aq := "SELECT ba.book_id, a.id, a.full_name FROM book_authors ba JOIN authors a ON a.id=ba.author_id " +
		"WHERE ba.book_id IN (" + placeholders + ") ORDER BY a.full_name"
	if err := s.collectRefs(ctx, aq, ids, idx, items, func(i int, id int64, v string) {
		items[i].Authors = append(items[i].Authors, AuthorRef{ID: id, Name: v})
	}); err != nil {
		return err
	}
	// Жанры.
	gq := "SELECT bg.book_id, g.id, g.code, g.subsection, g.title_en FROM book_genres bg JOIN genres g ON g.id=bg.genre_id " +
		"WHERE bg.book_id IN (" + placeholders + ") ORDER BY g.code"
	if err := s.fillBookGenres(ctx, gq, ids, idx, items); err != nil {
		return err
	}
	// Серии (+номер книги в серии).
	sq := "SELECT bs.book_id, se.id, se.title, bs.seq_no FROM book_series bs JOIN series se ON se.id=bs.series_id " +
		"WHERE bs.book_id IN (" + placeholders + ") ORDER BY se.title"
	rows, err := s.db.QueryContext(ctx, sq, ids...)
	if err != nil {
		return fmt.Errorf("store: book series: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var bookID, seriesID, seq int64
		var title string
		if err := rows.Scan(&bookID, &seriesID, &title, &seq); err != nil {
			return err
		}
		if i, ok := idx[bookID]; ok {
			items[i].Series = append(items[i].Series, SeriesRef{ID: seriesID, Title: title, Seq: int(seq)})
		}
	}
	return rows.Err()
}

// collectRefs выполняет запрос (book_id, ref_id, value) и раскладывает ссылки
// по книгам через add.
func (s *DBStore) collectRefs(ctx context.Context, q string, ids []any, idx map[int64]int,
	items []LibraryBook, add func(int, int64, string)) error {
	rows, err := s.db.QueryContext(ctx, q, ids...)
	if err != nil {
		return fmt.Errorf("store: book relations: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var bookID, refID int64
		var v string
		if err := rows.Scan(&bookID, &refID, &v); err != nil {
			return err
		}
		if i, ok := idx[bookID]; ok {
			add(i, refID, v)
		}
	}
	return rows.Err()
}

func (s *DBStore) fillBookGenres(ctx context.Context, q string, ids []any, index map[int64]int, items []LibraryBook) error {
	rows, err := s.db.QueryContext(ctx, q, ids...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var bookID int64
		var g GenreRef
		if err := rows.Scan(&bookID, &g.ID, &g.Code, &g.TitleRU, &g.TitleEN); err != nil {
			return err
		}
		if i, ok := index[bookID]; ok {
			items[i].Genres = append(items[i].Genres, g)
		}
	}
	return rows.Err()
}

func (s *DBStore) inList(n int) string {
	parts := make([]string, n)
	for i := 0; i < n; i++ {
		parts[i] = s.ph(i + 1)
	}
	return strings.Join(parts, ", ")
}

// BookAlphabet возвращает алфавитный указатель книг по первому символу search_title.
func (s *DBStore) BookAlphabet(ctx context.Context) ([]AlphabetItem, error) {
	return s.alphabet(ctx,
		"SELECT SUBSTR(search_title,1,1) AS k, COUNT(*) FROM books "+
			"WHERE search_title <> '' GROUP BY k ORDER BY k")
}

// AuthorAlphabet — указатель авторов по search_full_name.
func (s *DBStore) AuthorAlphabet(ctx context.Context) ([]AlphabetItem, error) {
	return s.alphabet(ctx,
		"SELECT SUBSTR(search_full_name,1,1) AS k, COUNT(*) FROM authors "+
			"WHERE search_full_name <> '' GROUP BY k ORDER BY k")
}

func (s *DBStore) SeriesAlphabet(ctx context.Context) ([]AlphabetItem, error) {
	return s.alphabet(ctx,
		"SELECT SUBSTR(search_title,1,1) AS k, COUNT(*) FROM series "+
			"WHERE search_title <> '' GROUP BY k ORDER BY k")
}

func (s *DBStore) alphabet(ctx context.Context, q string, args ...any) ([]AlphabetItem, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: alphabet: %w", err)
	}
	defer rows.Close()
	var out []AlphabetItem
	for rows.Next() {
		var it AlphabetItem
		if err := rows.Scan(&it.Key, &it.Count); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// SearchBooks ищет книги по подстроке в названии (case-insensitive), постранично.
func (s *DBStore) SearchBooks(ctx context.Context, q string, page, size int) (LibraryPage, error) {
	if strings.TrimSpace(q) == "" {
		return LibraryPage{Page: 1, Size: size}, nil
	}
	return s.ListBooks(ctx, BooksFilter{TitleContains: q}, page, size)
}

// NamedItem — автор/серия/жанр для списков библиотеки.
type NamedItem struct {
	ID    int64
	Title string
	Count int64
}

// ListAuthors возвращает авторов постранично (по алфавиту) с числом книг.
// prefix — фильтр по началу search_full_name (пусто — все).
func (s *DBStore) ListAuthors(ctx context.Context, prefix string, page, size int) ([]NamedItem, int64, error) {
	return s.listNamed(ctx, "authors", "search_full_name", "full_name", "book_authors", "author_id", prefixFilter(prefix, false), false, page, size)
}

func (s *DBStore) ListSeries(ctx context.Context, prefix string, page, size int) ([]NamedItem, int64, error) {
	return s.listNamed(ctx, "series", "search_title", "title", "book_series", "series_id", prefixFilter(prefix, false), false, page, size)
}

type nameFilter struct {
	value string
	exact bool
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func prefixFilter(prefix string, exact bool) nameFilter {
	key := strings.ToLower(prefix)
	if exact || key == "" {
		return nameFilter{value: key, exact: exact}
	}
	return nameFilter{value: likeEscaper.Replace(key) + "%"}
}

func nameContains(query string) nameFilter {
	key := strings.ToLower(strings.TrimSpace(query))
	if key == "" {
		return nameFilter{}
	}
	return nameFilter{value: "%" + likeEscaper.Replace(key) + "%"}
}

func (f nameFilter) condition(column, arg string) string {
	if f.exact {
		return column + " = " + arg
	}
	return column + " LIKE " + arg + ` ESCAPE '\'`
}

func (s *DBStore) SearchAuthors(ctx context.Context, query string, page, size int) ([]NamedItem, int64, error) {
	filter := nameContains(query)
	if filter.value == "" {
		return nil, 0, nil
	}
	return s.listNamed(ctx, "authors", "search_full_name", "full_name", "book_authors", "author_id", filter, true, page, size)
}

func (s *DBStore) SuggestAuthors(ctx context.Context, query string, limit int) ([]AuthorRef, error) {
	filter := nameContains(query)
	if filter.value == "" || limit <= 0 {
		return nil, nil
	}
	q := "SELECT id, full_name FROM authors WHERE " + filter.condition("search_full_name", s.ph(1)) +
		" ORDER BY search_full_name, id LIMIT " + s.ph(2)
	rows, err := s.db.QueryContext(ctx, q, filter.value, limit)
	if err != nil {
		return nil, fmt.Errorf("store: suggest authors: %w", err)
	}
	defer rows.Close()
	var result []AuthorRef
	for rows.Next() {
		var author AuthorRef
		if err := rows.Scan(&author.ID, &author.Name); err != nil {
			return nil, err
		}
		result = append(result, author)
	}
	return result, rows.Err()
}

func (s *DBStore) listNamed(ctx context.Context, table, sortCol, labelCol, joinTable, joinCol string,
	filter nameFilter, omitEmptyNames bool, page, size int) ([]NamedItem, int64, error) {
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 50
	}
	var conditions []string
	var args []any
	if omitEmptyNames {
		conditions = append(conditions, "t."+sortCol+" <> ''")
	}
	if filter.value != "" {
		args = append(args, filter.value)
		conditions = append(conditions, filter.condition("t."+sortCol, s.ph(1)))
	}
	where := ""
	if len(conditions) != 0 {
		where = " WHERE " + strings.Join(conditions, " AND ")
	}
	var total int64
	countQ := "SELECT COUNT(*) FROM " + table + " t" + where
	if err := s.db.QueryRowContext(ctx, countQ, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("store: %s count: %w", table, err)
	}
	offset := (page - 1) * size
	listQ := "SELECT t.id, t." + labelCol + ", " +
		"(SELECT COUNT(*) FROM " + joinTable + " j WHERE j." + joinCol + "=t.id) AS cnt " +
		"FROM " + table + " t" + where +
		" ORDER BY t." + sortCol + ", t.id LIMIT " + s.ph(len(args)+1) + " OFFSET " + s.ph(len(args)+2)
	listArgs := append(append([]any{}, args...), size, offset)
	rows, err := s.db.QueryContext(ctx, listQ, listArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("store: %s list: %w", table, err)
	}
	defer rows.Close()
	var out []NamedItem
	for rows.Next() {
		var it NamedItem
		if err := rows.Scan(&it.ID, &it.Title, &it.Count); err != nil {
			return nil, 0, err
		}
		out = append(out, it)
	}
	return out, total, rows.Err()
}

// GetBook возвращает одну книгу со связями по id (ErrNotFound, если нет).
const detailedBookCols = bookCols + ", b.translator, b.annotation_loaded"

func scanDetailedBook(row interface{ Scan(...any) error }) (LibraryBook, error) {
	var b LibraryBook
	var restricted int
	var translator sql.NullString
	var annotationLoaded sql.NullInt64
	if err := row.Scan(&b.ID, &b.Title, &b.Format, &b.SizeBytes, &b.Lang,
		&b.DocDate, &b.Annotation, &b.Path, &b.Filename, &restricted, &translator, &annotationLoaded); err != nil {
		return LibraryBook{}, err
	}
	b.Restricted = restricted != 0
	b.Translator, b.TranslatorLoaded = translator.String, translator.Valid
	b.AnnotationLoaded = annotationLoaded.Valid && annotationLoaded.Int64 != 0
	return b, nil
}

func (s *DBStore) GetBook(ctx context.Context, id int64) (LibraryBook, error) {
	b, err := scanDetailedBook(s.db.QueryRowContext(ctx,
		"SELECT "+detailedBookCols+" FROM books b WHERE b.id="+s.ph(1), id))
	if err == sql.ErrNoRows {
		return LibraryBook{}, ErrNotFound
	}
	if err != nil {
		return LibraryBook{}, err
	}
	items := []LibraryBook{b}
	if err := s.fillBookRelations(ctx, items); err != nil {
		return LibraryBook{}, err
	}
	return items[0], nil
}

// EntityName возвращает человекочитаемое название сущности по виду и id.
// kind: "author" | "series" | "genre". Пустая строка, если не найдено.
func (s *DBStore) EntityName(ctx context.Context, kind string, id int64) (string, error) {
	var table, col string
	switch kind {
	case "author":
		table, col = "authors", "full_name"
	case "series":
		table, col = "series", "title"
	case "genre":
		table, col = "genres", "subsection"
	default:
		return "", nil
	}
	var name string
	q := "SELECT " + col + " FROM " + table + " WHERE id=" + s.ph(1)
	err := s.db.QueryRowContext(ctx, q, id).Scan(&name)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("store: entity name: %w", err)
	}
	return name, nil
}

// ---------------------------------------------------------------------------
// Префиксный алфавитный указатель (как в старом web-интерфейсе).
// ---------------------------------------------------------------------------

// MatchesAlphabet проверяет только первый символ ключа указателя, включая кавычки и пробелы.
func MatchesAlphabet(key string, lang int) bool {
	r, _ := utf8.DecodeRuneInString(key)
	switch {
	case lang == 0 || key == "":
		return true
	case unicode.IsLetter(r) && unicode.Is(unicode.Cyrillic, r):
		return lang == 1
	case unicode.IsLetter(r) && unicode.Is(unicode.Latin, r):
		return lang == 2
	case unicode.IsDigit(r):
		return lang == 3
	default:
		return lang == 9
	}
}

type prefixCacheKey struct {
	table, col, prefix string
	length             int
}

// PrefixIndex — группировка по первым `length` символам колонки col таблицы table
// в пределах префикса `prefix` (может быть пустым) и фильтра по языку.
//
// Возвращает элементы (код префикса длиной length, число записей), которые
// начинаются с `prefix`. Используется для построения многоуровневого указателя.
func (s *DBStore) PrefixIndex(ctx context.Context, table, col string, length int,
	prefix string, lang int) ([]AlphabetItem, error) {
	if !MatchesAlphabet(prefix, lang) {
		return nil, nil
	}
	if length < 1 {
		length = 1
	}
	var args []any
	where := col + " <> ''"
	if prefix != "" {
		filter := prefixFilter(prefix, false)
		args = append(args, filter.value)
		where += " AND " + filter.condition(col, s.ph(1))
	}

	// SUBSTR(col,1,length): плейсхолдеры в PG не работают в length, но число
	// — константа, подставляем как литерал (safely, это int).
	q := fmt.Sprintf("SELECT SUBSTR(%s,1,%d) AS k, COUNT(*) FROM %s WHERE %s GROUP BY k ORDER BY k",
		col, length, table, where)
	cache := &s.prefixCounts
	if prefix == "" && length == 1 {
		cache = &s.rootPrefixes
	}
	items, err := cache.get(ctx, prefixCacheKey{table, col, prefix, length}, pageCacheTTL, func(ctx context.Context) ([]AlphabetItem, error) {
		return s.alphabet(ctx, q, args...)
	})
	if err != nil || lang == 0 || prefix != "" {
		return slices.Clone(items), err
	}
	return slices.DeleteFunc(slices.Clone(items), func(item AlphabetItem) bool {
		return !MatchesAlphabet(item.Key, lang)
	}), nil
}

func (s *DBStore) ListBooksByPrefix(ctx context.Context, prefix string, exact bool, page, size int) (LibraryPage, error) {
	f := BooksFilter{Letter: prefix, ExactLetter: exact}
	return s.ListBooks(ctx, f, page, size)
}

func (s *DBStore) ListAuthorsByPrefix(ctx context.Context, prefix string, exact bool, page, size int) ([]NamedItem, int64, error) {
	return s.listNamed(ctx, "authors", "search_full_name", "full_name", "book_authors", "author_id", prefixFilter(prefix, exact), true, page, size)
}

func (s *DBStore) ListSeriesByPrefix(ctx context.Context, prefix string, exact bool, page, size int) ([]NamedItem, int64, error) {
	return s.listNamed(ctx, "series", "search_title", "title", "book_series", "series_id", prefixFilter(prefix, exact), true, page, size)
}

// BookByPrefixAlphabet — книги по префиксу (для указателя книг).
func (s *DBStore) BookByPrefixIndex(ctx context.Context, length int, prefix string, lang int) ([]AlphabetItem, error) {
	return s.PrefixIndex(ctx, "books", "search_title", length, prefix, lang)
}

// RecentBooks возвращает последние добавленные книги (по id desc).
func (s *DBStore) RecentBooks(ctx context.Context, limit int) ([]LibraryBook, error) {
	if limit < 1 {
		limit = 3
	}
	if limit == 3 {
		books, err := s.recentBooks.get(ctx, limit, pageCacheTTL, func(ctx context.Context) ([]LibraryBook, error) {
			return s.loadRecentBooks(ctx, limit)
		})
		items := slices.Clone(books)
		for i := range items {
			items[i] = cloneBook(items[i])
		}
		return items, err
	}
	return s.loadRecentBooks(ctx, limit)
}

func (s *DBStore) loadRecentBooks(ctx context.Context, limit int) ([]LibraryBook, error) {
	q := "SELECT " + bookCols + " " +
		"FROM books b ORDER BY id DESC LIMIT " + s.ph(1)
	rows, err := s.db.QueryContext(ctx, q, limit)
	if err != nil {
		return nil, fmt.Errorf("store: recent books: %w", err)
	}
	return s.readBookList(ctx, rows)
}

func (s *DBStore) dialectIsPG() bool {
	return s.kind == config.DBPostgres
}

// LatestBooks возвращает книги, последние добавленные сверху (id DESC),
// постранично. Используется блоком «Новые поступления».
func (s *DBStore) LatestBooks(ctx context.Context, page, size int) (LibraryPage, error) {
	return s.ListBooks(ctx, BooksFilter{NewestFirst: true}, page, size)
}

// SaveBookAnnotation сохраняет аннотацию, вычитанную из файла книги, и
// выставляет флаг annotation_loaded = 1.
//
// Пустая строка значима ("посмотрели, аннотации нет"): именно флаг отличает
// её от "аннотацию ещё не читали" (NULL), иначе книгу без аннотации
// перечитывали бы при каждом показе карточки.
func (s *DBStore) SaveBookAnnotation(ctx context.Context, id int64, annotation string) error {
	q := "UPDATE books SET annotation = " + s.ph(1) +
		", annotation_loaded = 1 WHERE id = " + s.ph(2)
	if _, err := s.db.ExecContext(ctx, q, strings.TrimSpace(annotation), id); err != nil {
		return fmt.Errorf("store: save annotation: %w", err)
	}
	return nil
}
