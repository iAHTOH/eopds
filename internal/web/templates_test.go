package web

import (
	"bytes"
	"html/template"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/store"
)

// csrfTestFuncs — заглушки функций шаблонов для разбора в тестах:
// на этапе разбора html/template требует, чтобы функция существовала.
var csrfTestFuncs = template.FuncMap{
	"csrfField": func(any) template.HTML { return "" },
	"csrfToken": func(any) string { return "" },
	// printfMsg есть в шаблонах плашек (например, результата очистки кеша).
	"printfMsg":    printfMsgAny,
	"assetVersion": assetVersion,
}

func addCSRF(fm template.FuncMap) template.FuncMap {
	for k, v := range csrfTestFuncs {
		fm[k] = v
	}
	return fm
}

func TestLibBookListRendersSeriesSeq(t *testing.T) {
	tmpl := template.New("lib_book_list").Funcs(addCSRF(template.FuncMap{
		"T":    func(k string) string { return k },
		"kb":   func(n int64) string { return "0" },
		"trim": func(s string, n int) string { return s },
	}))
	if _, err := tmpl.ParseFS(templatesFS, "templates/lib_parts.html", "templates/library_books.html"); err != nil {
		t.Fatalf("parse: %v", err)
	}

	data := struct {
		Page struct {
			Items []store.LibraryBook
		}
		Pagination      Pagination
		ShelfMode       bool
		ViewCompactURL  string
		ViewDetailedURL string
		ListViewCompact bool
		Sort            string
		SortURLs        map[string]string
	}{}
	data.Page.Items = []store.LibraryBook{{
		ID:        51967,
		Title:     "Вендия 1. Город у священной реки",
		SizeBytes: 354000,
		Series:    []store.SeriesRef{{ID: 8219, Title: "Конан", Seq: 119}},
	}}

	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "lib_book_list", data); err != nil {
		t.Fatalf("execute: %v", err)
	}
	html := buf.String()

	if !strings.Contains(html, "Конан") {
		t.Fatalf("в мини-карточке нет названия серии:\n%s", html)
	}
	if !strings.Contains(html, "#119") {
		t.Fatalf("в мини-карточке нет номера серии (#119):\n%s", html)
	}
}

func TestBookCardRendersRatingAndComments(t *testing.T) {
	tmpl := template.New("layout").Funcs(addCSRF(template.FuncMap{
		"T":        func(k string) string { return k },
		"kb":       func(n int64) string { return "0" },
		"trim":     func(s string, n int) string { return s },
		"initial":  func(s string) string { return s },
		"div2":     div2,
		"seq":      seq,
		"mul2":     mul2,
		"langName": langName,
		"langCode": langCode,
		"roleName": roleName,
	}))
	if _, err := tmpl.ParseFS(templatesFS,
		"templates/layout.html", "templates/chrome.html",
		"templates/lib_parts.html", "templates/library_entities.html",
		"templates/settings_parts.html", "templates/library_book.html"); err != nil {
		t.Fatalf("parse: %v", err)
	}

	data := map[string]any{
		"Book":          store.LibraryBook{ID: 42, Title: "Тест", Format: "fb2", SizeBytes: 10},
		"User":          &store.User{ID: 1, Username: "reader"},
		"Rating":        store.RatingSummary{Count: 3, Avg: 3.5, MyScore: 7},
		"StarsMax":      5,
		"CommentMaxLen": 4000,
		"Comments": []store.BookComment{
			{ID: 9, BookID: 42, UserID: 1, UserName: "reader", Body: "Отлично!", CreatedAt: "2026-01-01T00:00:00Z", CanDelete: true},
		},
	}

	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		t.Fatalf("execute: %v", err)
	}
	html := buf.String()
	// library.css обязан подключаться в layout (иначе стили рейтинга/отзывов
	// и виджет звёзд не применяются).
	if !strings.Contains(html, "/static/css/library.css") {
		t.Fatalf("layout не подключает library.css:\n%s", html)
	}
	for _, want := range []string{
		`class="book-rating"`,
		`class="card book-comments"`,
		`class="rating-widget"`,
		`type="hidden"`,
		"reviews.comments",
		"Отлично!",
		`action="/library/book/42/rate"`,
		`action="/library/book/42/comment"`,
		`class="comment-input"`,
		`class="dl-link comment-send"`,
		`class="star half"`} {
		if !strings.Contains(html, want) {
			t.Fatalf("в карточке книги нет %q:\n%s", want, html)
		}
	}
	// Ползунок и отдельная кнопка «Оценить» больше не нужны: оценка — кликом.
	for _, bad := range []string{`type="range"`, `rating-range`} {
		if strings.Contains(html, bad) {
			t.Fatalf("в карточке осталось устаревшее: %q", bad)
		}
	}
}

// На чистой установке список пуст, и первая строка создаётся из отдельного шаблона.
func TestScanSettingsHasRowTemplate(t *testing.T) {
	tmpl := template.New("layout").Funcs(addCSRF(template.FuncMap{
		"T":        func(k string) string { return k },
		"langName": func(int) string { return "" },
		"langCode": func(string) int { return 9 },
		"roleName": roleName,
		"kb":       func(int64) string { return "0" },
		"trim":     func(s string, n int) string { return s },
		"initial":  func(s string) string { return s },
		"div2":     div2,
		"seq":      seq,
		"mul2":     mul2,
	}))
	if _, err := tmpl.ParseFS(templatesFS,
		"templates/layout.html", "templates/chrome.html",
		"templates/lib_parts.html", "templates/library_entities.html",
		"templates/settings_parts.html", "templates/settings.html"); err != nil {
		t.Fatalf("parse: %v", err)
	}

	data := map[string]any{
		"User":      &store.User{ID: 1, Username: "admin", Role: "admin", IsRoot: true},
		"IsAdmin":   true,
		"Sec":       "scan",
		"NavGroups": []any{},
		"ScanPaths": []string{}, // пусто, как на чистой установке
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		t.Fatalf("execute: %v", err)
	}
	html := buf.String()
	if !strings.Contains(html, `id="scan-dir-tpl"`) {
		t.Fatalf("нет эталона строки каталога #scan-dir-tpl (плюсик не работает):\n%s", html)
	}
	// Кнопка «плюс» теперь в самой строке каталога (сразу за «минусом»),
	// а не отдельной кнопкой под списком.
	if !strings.Contains(html, `class="icon-btn dir-add"`) {
		t.Fatalf("нет кнопки добавления каталога .dir-add")
	}
	if !strings.Contains(html, `class="icon-btn dir-remove"`) {
		t.Fatalf("нет кнопки удаления каталога .dir-remove")
	}
	// Описания пунктов спрятаны под знак вопроса (как в «Журнале»):
	// видимых подписей под переключателями нет, текст — в data-tip.
	for _, hidden := range []string{
		`style="margin:.2rem 0 0">scan.use_inpx_save_hint`,
		`style="margin:.2rem 0 0">scan.import_restricted_off`,
		`<p class="muted">settings.scan_dirs_hint</p>`,
		`<p class="muted small">scan.formats_hint</p>`,
		`<p class="muted small">scan.note</p>`,
		`<p class="muted small">sched.hint`,
		`<p class="muted">settings.clear_cache_hint</p>`,
		`<p class="muted">settings.clear_library_hint</p>`,
	} {
		if strings.Contains(html, hidden) {
			t.Errorf("видимое описание пункта должно быть скрыто под знаком вопроса: %q", hidden)
		}
	}
	// В тестах T — заглушка, возвращающая ключ, поэтому проверяем ключи.
	for _, tip := range []string{
		`data-tip="settings.scan_dirs_hint scan.formats_hint"`,
		`data-tip="scan.use_inpx_hint scan.use_inpx_save_hint"`,
		`data-tip="scan.import_restricted_hint scan.import_restricted_off"`,
		`data-tip="scan.note"`,
		`data-tip="sched.hint"`,
		`data-tip="settings.clear_cache_hint"`,
		`data-tip="settings.clear_library_hint"`,
	} {
		if !strings.Contains(html, tip) {
			t.Errorf("нет подсказки-вопроса %q", tip)
		}
	}
	if strings.Contains(html, `title="scan.use_inpx_hint"`) || strings.Contains(html, `title="scan.import_restricted_hint"`) {
		t.Error("подсказки переключателей должны быть в знаке вопроса, а не в title")
	}
	// Поле расписания и кнопка сохранения — в одной компактной строке,
	// без отдельной растянутой на всю ширину кнопки под полем.
	_, schedTail, ok := strings.Cut(html, `action="/settings/scan/schedule"`)
	if !ok {
		t.Fatal("нет формы расписания сканирования")
	}
	sched, _, _ := strings.Cut(schedTail, "</form>")
	ii, ib := strings.Index(sched, `id="scan-schedule-input"`), strings.Index(sched, `scan.schedule_save`)
	if ii < 0 || ib < 0 || ib < ii || !strings.Contains(sched, `class="schedule-row"`) {
		t.Fatalf("поле расписания и кнопка сохранения должны быть в одной строке: %q", sched)
	}
	if strings.Contains(sched, `class="form-actions"`) || strings.Contains(sched, `btn btn-primary`) ||
		strings.Contains(sched, `btn-accent`) || !strings.Contains(sched, `<button type="submit" class="btn">scan.schedule_save</button>`) {
		t.Fatalf("кнопка сохранения расписания должна быть компактной и обычной в строке с полем: %q", sched)
	}
	// Кеш и опасная зона: компактная строка действия сразу под заголовком.
	for _, tc := range []struct {
		action string
		want   string
	}{
		{`/settings/clear-cache`, `class="btn" id="clear-cache-btn"`},
		{`/settings/clear-library`, `class="btn btn-dark-danger" id="clear-lib-btn"`},
	} {
		_, tail, ok := strings.Cut(html, `action="`+tc.action+`"`)
		if !ok {
			t.Fatalf("нет формы %s", tc.action)
		}
		form, _, _ := strings.Cut(tail, "</form>")
		if strings.Contains(form, `form-actions`) || !strings.Contains(form, `class="section-action"`) ||
			!strings.Contains(form, tc.want) {
			t.Errorf("форма %s должна быть компактной строкой действия: %q", tc.action, form)
		}
	}
	// При пустом списке каталогов в форме всё равно остаётся одно поле ввода:
	// одна строка в самом списке и одна в скрытом <template> для клонирования.
	if n := strings.Count(html, `class="scan-dir-row"`); n < 2 {
		t.Fatalf("при пустых ScanPaths в форме должно оставаться поле ввода каталога (строк: %d)", n)
	}
	// Переключатель «использовать INPX, если он есть» присутствует и выключен.
	if !strings.Contains(html, `name="use_inpx"`) {
		t.Fatalf("нет переключателя use_inpx в форме каталогов")
	}
	if strings.Contains(html, `name="use_inpx" value="1" checked`) {
		t.Fatalf("use_inpx должен быть выключен при пустой настройке")
	}
}

func TestScanSettingsINPXChecked(t *testing.T) {
	tmpl := template.New("layout").Funcs(addCSRF(template.FuncMap{
		"T":        func(k string) string { return k },
		"langName": func(int) string { return "" },
		"langCode": func(string) int { return 9 },
		"roleName": roleName,
		"kb":       func(int64) string { return "0" },
		"trim":     func(s string, n int) string { return s },
		"initial":  func(s string) string { return s },
		"div2":     div2,
		"seq":      seq,
		"mul2":     mul2,
	}))
	if _, err := tmpl.ParseFS(templatesFS,
		"templates/layout.html", "templates/chrome.html",
		"templates/lib_parts.html", "templates/library_entities.html",
		"templates/settings_parts.html", "templates/settings.html"); err != nil {
		t.Fatalf("parse: %v", err)
	}
	data := map[string]any{
		"User":        &store.User{ID: 1, Username: "admin", Role: "admin", IsRoot: true},
		"IsAdmin":     true,
		"Sec":         "scan",
		"NavGroups":   []any{},
		"ScanPaths":   []string{"/books"},
		"ScanUseINPX": true,
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		t.Fatalf("execute: %v", err)
	}
	// Атрибуты у input могут идти в любом порядке (мы добавляем id), поэтому
	// проверяем сам элемент, а не точную подстроку с пробелом.
	html := buf.String()
	i := strings.Index(html, `name="use_inpx"`)
	if i < 0 {
		t.Fatalf("переключатель use_inpx не найден")
	}
	tag := html[i:]
	if j := strings.IndexByte(tag, '>'); j > 0 {
		tag = tag[:j]
	}
	if !strings.Contains(tag, "checked") {
		t.Fatalf("переключатель use_inpx не отмечен при включённой настройке: %q", tag)
	}
}

// Обе кнопки нужны в каждой строке. Удаление единственной строки очищает поле.
func TestScanDirRowButtons(t *testing.T) {
	tmpl := template.New("layout").Funcs(addCSRF(template.FuncMap{
		"T":        func(k string) string { return k },
		"langName": func(int) string { return "" },
		"langCode": func(string) int { return 9 },
		"roleName": roleName,
		"kb":       func(int64) string { return "0" },
		"trim":     func(s string, n int) string { return s },
		"initial":  func(s string) string { return s },
		"div2":     div2,
		"seq":      seq,
		"mul2":     mul2,
	}))
	if _, err := tmpl.ParseFS(templatesFS,
		"templates/layout.html", "templates/chrome.html",
		"templates/lib_parts.html", "templates/library_entities.html",
		"templates/settings_parts.html", "templates/settings.html"); err != nil {
		t.Fatalf("parse: %v", err)
	}
	data := map[string]any{
		"User":      &store.User{ID: 1, Username: "admin", Role: "admin", IsRoot: true},
		"IsAdmin":   true,
		"Sec":       "scan",
		"NavGroups": []any{},
		// Один каталог: кнопка «минус» отрисована, но скрыта до добавления
		// второго (это делает syncRemove в JS).
		"ScanPaths": []string{"/books"},
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		t.Fatalf("execute: %v", err)
	}
	html := buf.String()

	rows := strings.Count(html, `class="scan-dir-row"`)
	if rows != 2 {
		// Одна строка в списке + эталон в <template>.
		t.Errorf("строк .scan-dir-row = %d, ожидалось 2 (список + эталон)", rows)
	}
	if strings.Count(html, `class="icon-btn dir-add"`) != rows {
		t.Errorf("кнопок .dir-add = %d, ожидалось по одной в каждой строке (%d)",
			strings.Count(html, `class="icon-btn dir-add"`), rows)
	}
	if strings.Count(html, `class="icon-btn dir-remove"`) != rows {
		t.Errorf("кнопок .dir-remove = %d, ожидалось по одной в каждой строке (%d)",
			strings.Count(html, `class="icon-btn dir-remove"`), rows)
	}
	// Отдельной кнопки добавления под списком больше нет.
	if strings.Contains(html, `id="add-scan-dir"`) {
		t.Error("кнопка #add-scan-dir должна быть убрана: плюс теперь в строке")
	}
	if !strings.Contains(html, `value="/books"`) {
		t.Error("значение каталога не попало в строку")
	}
}
