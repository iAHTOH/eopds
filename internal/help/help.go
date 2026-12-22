// Package help собирает руководство пользователя из markdown-документов
// каталога docs: оглавление, главы, подразделы и сравнения для ссылок.
//
// Тексты одни и те же, что лежат в репозитории на GitHub: отдельной копии
// для сайта нет. Группы и порядок глав задаёт docs/README.md.
package help

import (
	"bytes"
	"fmt"
	"html"
	"html/template"
	"io/fs"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	gmhtml "github.com/yuin/goldmark/renderer/html"
)

const (
	// repoBlobURL — адрес файла в репозитории: туда ведут ссылки на то,
	// чего нет в руководстве (compose-файлы, исходники, SECURITY.md).
	repoBlobURL = "https://github.com/iAHTOH/eopds/blob/dev/"
	// wordsPerMinute — темп чтения для оценки времени на карточке главы.
	wordsPerMinute = 180
	// summaryLimit — предел длины аннотации в карточке.
	summaryLimit = 200
)

// Section — подраздел главы (заголовок ## или ###) для оглавления.
type Section struct {
	ID    string
	Title string
	Level int
}

// Page — одна глава руководства.
type Page struct {
	Slug     string // путь без .md: guide/speech; он же адрес /help/<Slug>
	File     string // путь файла относительно docs: guide/speech.md
	Title    string // H1 главы
	Summary  string // первый абзац, он же аннотация карточки
	Group    string // название группы из docs/README.md
	Order    int    // сквозной номер главы в руководстве
	Sections []Section
	Anchors  map[string]string // якорь GitHub -> id раздела, для ссылок вида speech.md#раздел
	Body     template.HTML     // markdown главы без H1
	Minutes  int               // оценка времени чтения
	Prev     *Page
	Next     *Page
}

// Group — группа глав (раздел ## в docs/README.md).
type Group struct {
	Title string
	Pages []*Page
}

// Book — всё руководство целиком.
type Book struct {
	Title   string
	Summary string
	Version string
	Groups  []*Group
	Pages   map[string]*Page
	Order   []*Page
}

var (
	md = goldmark.New(
		goldmark.WithExtensions(extension.Table, extension.Strikethrough,
			extension.Linkify, extension.TaskList),
		goldmark.WithRendererOptions(gmhtml.WithUnsafe()),
	)

	groupRe = regexp.MustCompile(`^##\s+(.+?)\s*$`)
	itemRe  = regexp.MustCompile(`^\s*[-*]\s+\[([^\]]+)\]\(([^)\s]+)\)`)
	h1Re    = regexp.MustCompile(`(?m)^#\s+(.+?)\s*$`)
	headRe  = regexp.MustCompile(`(?s)<h([1-4])>(.*?)</h([1-4])>`)
	paraRe  = regexp.MustCompile(`(?s)<p>(.*?)</p>`)
	linkRe  = regexp.MustCompile(`(<a\s[^>]*?href=")([^"]+)(")`)
	imgRe   = regexp.MustCompile(`(<img\s[^>]*?src=")([^"]+)(")`)
	tagRe   = regexp.MustCompile(`(?s)<[^>]*>`)

	// anchorParaRe находит одиночный якорь <a id="..."></a>, который goldmark
	// заворачивает в абзац.
	anchorParaRe = regexp.MustCompile(`(?s)<p>\s*(<a id="[^"]+"></a>)\s*</p>`)
)

// Load читает оглавление и все главы руководства из fsys (корень — docs).
// version попадает в карточку руководства как «соответствует сборке».
func Load(fsys fs.FS, version string) (*Book, error) {
	readme, err := fs.ReadFile(fsys, "README.md")
	if err != nil {
		return nil, fmt.Errorf("руководство: оглавление: %w", err)
	}

	book := &Book{Pages: make(map[string]*Page), Version: version}
	book.Title, book.Summary = h1AndSummary(string(readme))

	type pageHTML struct {
		page *Page
		body string
	}
	var rendered []*pageHTML

	order := 0
	for _, g := range parseIndex(string(readme)) {
		group := &Group{Title: g.title}
		for _, it := range g.items {
			target := it.target
			if !strings.HasSuffix(strings.ToLower(target), ".md") {
				continue
			}
			src, err := fs.ReadFile(fsys, target)
			if err != nil {
				// Файл вне docs (например, ../SECURITY.md): в /help не входит.
				continue
			}
			slug := slugOf(target)
			if _, dup := book.Pages[slug]; dup {
				continue
			}
			order++
			page := &Page{Slug: slug, File: target, Group: g.title, Order: order}
			body, sectionList, anchors, title := renderChapter(string(src))
			page.Title = title
			if page.Title == "" {
				page.Title = html.UnescapeString(it.title)
			}
			page.Sections = sectionList
			page.Anchors = anchors
			page.Summary, page.Minutes = summaryOf(body)
			book.Pages[slug] = page
			book.Order = append(book.Order, page)
			group.Pages = append(group.Pages, page)
			rendered = append(rendered, &pageHTML{page: page, body: body})
		}
		if len(group.Pages) > 0 {
			book.Groups = append(book.Groups, group)
		}
	}

	for i, rp := range rendered {
		rp.page.Body = template.HTML(rewriteLinks(rp.body, rp.page.Slug, book))
		if i > 0 {
			rp.page.Prev = rendered[i-1].page
		}
		if i+1 < len(rendered) {
			rp.page.Next = rendered[i+1].page
		}
	}

	// Карточка руководства: аннотация из оглавления, если её нет — из первой главы.
	if book.Summary == "" && len(book.Order) > 0 {
		book.Summary = book.Order[0].Summary
	}
	return book, nil
}

type indexItem struct{ title, target string }
type indexGroup struct {
	title string
	items []indexItem
}

// parseIndex разбирает docs/README.md: ## — группа, - [Название](файл.md) — глава.
func parseIndex(src string) []indexGroup {
	var out []indexGroup
	for _, line := range strings.Split(src, "\n") {
		if m := groupRe.FindStringSubmatch(line); m != nil {
			out = append(out, indexGroup{title: cleanText(m[1])})
			continue
		}
		m := itemRe.FindStringSubmatch(line)
		if m == nil || len(out) == 0 {
			continue
		}
		target := m[2]
		if i := strings.IndexByte(target, '#'); i >= 0 {
			target = target[:i]
		}
		out[len(out)-1].items = append(out[len(out)-1].items, indexItem{title: m[1], target: path.Clean(target)})
	}
	return out
}

// slugOf превращает путь файла в адрес главы: guide/speech.md -> guide/speech,
// deploy/dev-env/README.md -> deploy/dev-env.
func slugOf(target string) string {
	slug := strings.TrimSuffix(path.Clean(target), ".md")
	if path.Base(slug) == "README" {
		slug = path.Dir(slug)
	}
	if slug == "." {
		slug = "index"
	}
	return slug
}

// h1AndSummary достаёт заголовок и первый абзац из markdown-заголовка страницы.
func h1AndSummary(src string) (string, string) {
	var buf bytes.Buffer
	if err := md.Convert([]byte(src), &buf); err != nil {
		return "", ""
	}
	summary, _ := summaryOf(buf.String())
	var title string
	if m := h1Re.FindStringSubmatch(src); m != nil {
		title = cleanText(m[1])
	} else if m := headRe.FindStringSubmatch(buf.String()); m != nil && m[1] == "1" {
		title = cleanText(m[2])
	}
	return title, summary
}

// renderChapter превращает markdown главы в HTML: назначает id заголовкам,
// запоминает разделы для оглавления и возвращает карту якорей GitHub -> id.
func renderChapter(src string) (body string, sections []Section, anchors map[string]string, title string) {
	var buf bytes.Buffer
	if err := md.Convert([]byte(src), &buf); err != nil {
		return "", nil, nil, ""
	}
	out := buf.String()
	anchors = make(map[string]string)

	// Явные якоря <a id="..."></a> из документа снимаем с абзаца: иначе
	// пустой абзац становится аннотацией главы и добавляет отступ.
	out = anchorParaRe.ReplaceAllString(out, "$1")

	// Титул главы показываем шаблоном, из тела его убираем.
	if m := headRe.FindStringSubmatch(out); m != nil && m[1] == "1" {
		title = cleanText(m[2])
		out = strings.Replace(out, m[0], "", 1)
	}

	used := make(map[string]int)
	out = headRe.ReplaceAllStringFunc(out, func(h string) string {
		m := headRe.FindStringSubmatch(h)
		level := m[1]
		text := cleanText(m[2])
		id := slugify(text)
		if id == "" {
			id = "section-" + level
		}
		used[id]++
		if n := used[id]; n > 1 {
			id = fmt.Sprintf("%s-%d", id, n)
		}
		gh := ghAnchor(text)
		if gh != "" {
			if _, ok := anchors[gh]; !ok {
				anchors[gh] = id
			}
		}
		if level == "2" || level == "3" {
			lvl := 2
			if level == "3" {
				lvl = 3
			}
			sections = append(sections, Section{ID: id, Title: text, Level: lvl})
		}
		return `<h` + level + ` id="` + id + `">` + m[2] + `</h` + level + `>`
	})
	return strings.TrimSpace(out), sections, anchors, title
}

// summaryOf берёт первый абзац как аннотацию и оценивает время чтения.
func summaryOf(body string) (string, int) {
	text := cleanText(body)
	minutes := len(strings.Fields(text)) / wordsPerMinute
	if minutes < 1 {
		minutes = 1
	}
	m := paraRe.FindStringSubmatch(body)
	if m == nil {
		return "", minutes
	}
	summary := cleanText(m[1])
	runes := []rune(summary)
	if len(runes) > summaryLimit {
		cut := string(runes[:summaryLimit])
		if i := strings.LastIndex(cut, " "); i > summaryLimit/2 {
			cut = cut[:i]
		}
		summary = strings.TrimRight(cut, " ,;:.-") + "…"
	}
	return summary, minutes
}

// rewriteLinks переписывает ссылки главы: markdown-документы ведут на /help,
// картинки — на /help/img, остальное (исходники, compose) — на GitHub.
func rewriteLinks(body, slug string, book *Book) string {
	body = linkRe.ReplaceAllStringFunc(body, func(s string) string {
		m := linkRe.FindStringSubmatch(s)
		href := html.UnescapeString(m[2])
		return m[1] + html.EscapeString(targetURL(href, slug, book, false)) + m[3]
	})
	body = imgRe.ReplaceAllStringFunc(body, func(s string) string {
		m := imgRe.FindStringSubmatch(s)
		src := html.UnescapeString(m[2])
		return m[1] + html.EscapeString(targetURL(src, slug, book, true)) + m[3]
	})
	return body
}

// targetURL вычисляет адрес ссылки или картинки из markdown-главы.
func targetURL(ref, slug string, book *Book, isImg bool) string {
	if ref == "" || strings.HasPrefix(ref, "#") ||
		strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://") ||
		strings.HasPrefix(ref, "mailto:") || strings.HasPrefix(ref, "data:") {
		return ref
	}
	target, anchor, hasAnchor := ref, "", false
	if i := strings.IndexByte(ref, '#'); i >= 0 {
		target, anchor, hasAnchor = ref[:i], ref[i+1:], true
	}
	if target == "" {
		return ref
	}
	dir := path.Dir(slug)
	if dir == "." {
		dir = ""
	}
	// Путь относительно docs: и для файлов, и для картинок.
	rel := path.Clean(path.Join(dir, html.UnescapeString(target)))
	if isImg {
		if strings.HasPrefix(rel, "..") {
			return repoURL(path.Clean(path.Join("docs", rel)))
		}
		return "/help/" + rel
	}
	if strings.HasSuffix(strings.ToLower(rel), ".md") && !strings.HasPrefix(rel, "..") {
		targetSlug := slugOf(rel)
		if page, ok := book.Pages[targetSlug]; ok {
			url := "/help/" + targetSlug
			if hasAnchor {
				if id, ok := anchorsOf(page, anchor); ok {
					url += "#" + id
				}
			}
			return url
		}
	}
	return repoURL(path.Clean(path.Join("docs", rel)))
}

// anchorsOf переводит якорь GitHub (русский заголовок) в наш id раздела.
func anchorsOf(page *Page, anchor string) (string, bool) {
	if anchor == "" {
		return "", false
	}
	want := anchor
	if decoded, err := url.PathUnescape(anchor); err == nil {
		want = decoded
	}
	if id, ok := page.Anchors[want]; ok {
		return id, true
	}
	for _, s := range page.Sections {
		if s.ID == want || s.ID == slugify(want) {
			return s.ID, true
		}
	}
	return "", false
}

// repoURL собирает ссылку на файл репозитория (путь от корня репозитория).
func repoURL(repoPath string) string {
	repoPath = strings.TrimPrefix(path.Clean(repoPath), "../")
	return repoBlobURL + repoPath
}

// cleanText убирает теги и HTML-сущности, оставляя читаемый текст.
func cleanText(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(stripTags(s))), " ")
}

// stripTags удаляет HTML-теги.
func stripTags(s string) string {
	return tagRe.ReplaceAllString(s, "")
}
