// Package fb2render преобразует тело FB2 в HTML для читалки и EPUB.
// Текст и атрибуты экранируются, встроенные изображения и сноски обрабатываются отдельно.
package fb2render

import (
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"sort"
	"strings"

	"github.com/iAHTOH/eopds/internal/media/charset"
)

// ErrNotFB2 возвращается, если корневой элемент не <FictionBook>.
var ErrNotFB2 = errors.New("not a FictionBook")

var (
	// ErrTooDeep возвращается при слишком глубокой вложенности XML.
	ErrTooDeep = errors.New("fb2render: document nesting too deep")
	// ErrTooLarge возвращается при превышении лимита числа узлов документа.
	ErrTooLarge = errors.New("fb2render: document too large")
)

const (
	// maxNestingDepth ограничивает глубину дерева и обхода, чтобы глубоко
	// вложенный FB2 не приводил к переполнению стека или чрезмерной памяти.
	maxNestingDepth = 128
	maxNodes        = 1_000_000
)

// TOCItem — пункт оглавления (заголовок секции первого/второго уровня).
type TOCItem struct {
	ID    string
	Title string
	Level int
}

// Image — встроенная в FB2 картинка (для выноса в файлы, например в EPUB).
type Image struct {
	// ID — идентификатор <binary> без '#' (на него ссылается <image href>).
	ID string
	// MediaType — MIME-тип (image/jpeg, image/png, ...).
	MediaType string
	// Data — декодированные байты изображения.
	Data []byte
}

type Result struct {
	// HTML — тело книги в виде HTML-фрагмента (без <html>/<body>).
	HTML string
	// TOC — оглавление (в порядке следования).
	TOC []TOCItem
	// Images — встроенные картинки (в порядке <binary>).
	Images []Image
}

type Options struct {
	// ImageURL, если задан, используется для построения адреса картинки
	// по её id вместо встраивания data URI. Например, для
	// func(id string) string { return "/library/book/123/img/" + id }.
	// Если nil — картинки встраиваются как data:<mime>;base64,...
	ImageURL func(id string) string
	// WithNotes — включать ли блок примечаний (<body name="notes">) в конце.
	WithNotes bool
}

// Render читает FB2 из r и возвращает отрендеренное тело и оглавление.
// Возвращает ErrNotFB2, если это не FB2.
func Render(r io.Reader, opt Options) (Result, error) {
	b, err := parse(r)
	if err != nil {
		return Result{}, err
	}
	return b.render(opt)
}

// ---------------------------------------------------------------------------
// Внутреннее представление документа.
//
// Важно сохранять порядок смешанного контента: «текст <strong>x</strong>
// текст» — текст до, элемент и текст после идут по порядку. Поэтому каждый
// узел хранит последовательность item (текст ИЛИ дочерний элемент).
// ---------------------------------------------------------------------------

// item — элемент упорядоченного контента: либо текст, либо дочерний узел.
type item struct {
	text string
	elem *node
}

type node struct {
	name    string
	attrs   map[string]string
	content []item
}

type binary struct {
	id        string
	mediaType string // content-type
	data      string // base64 (как в исходнике)
}

type doc struct {
	body  *node // первое <body> (основной текст)
	notes *node // <body name="notes"> (примечания), если есть
	bin   map[string]*binary
}

func parse(r io.Reader) (*doc, error) {
	dec := charset.NewXMLDecoder(r)

	var (
		allBodies []*node
		allBin    = map[string]*binary{}
		stack     []*node // путь от корня (корень не входит)
		foundRoot bool
		nodeCount int
	)

	// appendItem добавляет текст/элемент в текущий контейнер.
	appendItem := func(it item) {
		if len(stack) == 0 {
			return
		}
		n := stack[len(stack)-1]
		// Сливаем соседние текстовые куски.
		if it.elem == nil && len(n.content) > 0 {
			last := &n.content[len(n.content)-1]
			if last.elem == nil {
				last.text += it.text
				return
			}
		}
		n.content = append(n.content, it)
	}

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			// Терпимый режим: останавливаемся, но используем то, что есть.
			if !foundRoot {
				return nil, err
			}
			break
		}

		switch t := tok.(type) {
		case xml.StartElement:
			name := localName(t.Name.Local)
			if !foundRoot {
				// Корень может быть FictionBook в разном регистре.
				if !strings.EqualFold(name, "fictionbook") {
					return nil, ErrNotFB2
				}
				foundRoot = true
				continue
			}
			// <binary> содержит большой base64-блок: читаем целиком и
			// сохраняем отдельно, в дерево не добавляем.
			if name == "binary" {
				var data string
				if err := dec.DecodeElement(&data, &t); err != nil {
					continue // битый binary не критичен
				}
				id := attrsMap(t.Attr)["id"]
				mt := normalizeMediaType(attrsMap(t.Attr)["content-type"])
				if id != "" {
					allBin[id] = &binary{id: id, mediaType: mt, data: strings.TrimSpace(data)}
				}
				continue
			}
			if len(stack) >= maxNestingDepth {
				return nil, ErrTooDeep
			}
			nodeCount++
			if nodeCount > maxNodes {
				return nil, ErrTooLarge
			}
			n := &node{name: name, attrs: attrsMap(t.Attr)}
			appendItem(item{elem: n})
			if name == "body" {
				allBodies = append(allBodies, n)
			}
			stack = append(stack, n)
		case xml.CharData:
			if len(stack) == 0 {
				continue
			}
			if s := string(t); s != "" {
				appendItem(item{text: s})
			}
		case xml.EndElement:
			if len(stack) == 0 {
				continue
			}
			stack = stack[:len(stack)-1]
		}
	}

	if !foundRoot {
		return nil, ErrNotFB2
	}

	d := &doc{bin: allBin}
	for _, b := range allBodies {
		if strings.EqualFold(b.attrs["name"], "notes") {
			if d.notes == nil {
				d.notes = b
			}
			continue
		}
		if d.body == nil {
			d.body = b
		}
	}
	if d.body == nil {
		d.body = &node{name: "body"}
	}
	return d, nil
}

var allowedImageMediaTypes = map[string]bool{
	"image/jpeg":    true,
	"image/png":     true,
	"image/gif":     true,
	"image/webp":    true,
	"image/svg+xml": true,
}

// normalizeMediaType разбирает content-type из FB2 и пропускает только
// безопасные MIME-типы изображений. Неизвестные/некорректные значения
// заменяются на image/jpeg, чтобы тип не ломал data URI и OPF.
func normalizeMediaType(mt string) string {
	if parsed, _, err := mime.ParseMediaType(strings.TrimSpace(mt)); err == nil {
		parsed = strings.ToLower(parsed)
		if allowedImageMediaTypes[parsed] {
			return parsed
		}
	}
	return "image/jpeg"
}

// localName убирает namespace-префикс (например, "l:href" → "href").
func localName(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, ':'); i >= 0 {
		s = s[i+1:]
	}
	return strings.ToLower(s)
}

// attrsMap нормализует имена атрибутов (без префикса).
func attrsMap(attrs []xml.Attr) map[string]string {
	m := make(map[string]string, len(attrs))
	for _, a := range attrs {
		m[localName(a.Name.Local)] = a.Value
	}
	return m
}

// children возвращает только дочерние элементы (без текста).
func (n *node) children() []*node {
	var out []*node
	for _, it := range n.content {
		if it.elem != nil {
			out = append(out, it.elem)
		}
	}
	return out
}

func (n *node) plainText() string {
	type frame struct {
		elem  *node
		text  string
		depth int
	}
	var sb strings.Builder
	stack := []frame{{elem: n}}
	for len(stack) > 0 {
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if f.elem == nil {
			if s := strings.TrimSpace(f.text); s != "" {
				if sb.Len() > 0 {
					sb.WriteByte(' ')
				}
				sb.WriteString(s)
			}
			continue
		}
		if f.depth >= maxNestingDepth {
			// Дерево уже ограничено в parse; защита на случай ручной сборки.
			continue
		}
		for i := len(f.elem.content) - 1; i >= 0; i-- {
			it := f.elem.content[i]
			if it.elem != nil {
				stack = append(stack, frame{elem: it.elem, depth: f.depth + 1})
			} else {
				stack = append(stack, frame{text: it.text, depth: f.depth})
			}
		}
	}
	return sb.String()
}

func (d *doc) render(opt Options) (Result, error) {
	var sb strings.Builder
	var toc []TOCItem

	r := &renderer{sb: &sb, d: d, opt: opt, toc: &toc}
	var initial []renderTask
	for _, it := range d.body.content {
		if it.elem != nil {
			initial = append(initial, renderTask{kind: taskNode, node: it.elem, depth: 1})
		} else if s := strings.TrimSpace(it.text); s != "" {
			initial = append(initial, renderTask{kind: taskLiteral, text: "<p>" + html.EscapeString(s) + "</p>"})
		}
	}
	if err := r.run(initial); err != nil {
		return Result{}, err
	}

	if opt.WithNotes && d.notes != nil {
		if err := r.renderNotes(d.notes); err != nil {
			return Result{}, err
		}
	}

	// Изображения: декодируем все <binary> (для выноса в файлы EPUB и т.п.).
	var images []Image
	for _, b := range d.binAll() {
		raw, err := base64.StdEncoding.DecodeString(b.data)
		if err != nil {
			continue
		}
		mt := b.mediaType
		if mt == "" {
			mt = "image/jpeg"
		}
		images = append(images, Image{ID: b.id, MediaType: mt, Data: raw})
	}

	return Result{HTML: sb.String(), TOC: toc, Images: images}, nil
}

// binAll возвращает бинари в стабильном порядке (по id), чтобы результат
// рендера был детерминированным.
func (d *doc) binAll() []*binary {
	ids := make([]string, 0, len(d.bin))
	for id := range d.bin {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]*binary, 0, len(ids))
	for _, id := range ids {
		out = append(out, d.bin[id])
	}
	return out
}

type renderer struct {
	sb  *strings.Builder
	d   *doc
	opt Options
	toc *[]TOCItem
}

type renderTaskKind int

const (
	taskLiteral renderTaskKind = iota
	taskNode
	taskInline
	taskTitle
)

// renderTask — элемент стека итеративного обхода дерева документа.
type renderTask struct {
	kind  renderTaskKind
	node  *node
	text  string
	level int
	depth int
}

// run выполняет обход дерева без рекурсии. Глубина ограничена, чтобы
// вложенный документ не мог переполнить стек вызовов.
func (r *renderer) run(initial []renderTask) error {
	stack := make([]renderTask, 0, len(initial)+16)
	pushAll := func(tasks []renderTask) {
		for i := len(tasks) - 1; i >= 0; i-- {
			stack = append(stack, tasks[i])
		}
	}
	pushAll(initial)

	for len(stack) > 0 {
		t := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if t.depth > maxNestingDepth {
			return ErrTooDeep
		}

		switch t.kind {
		case taskLiteral:
			r.sb.WriteString(t.text)
		case taskInline:
			r.runInline(t, pushAll)
		case taskTitle:
			r.runTitle(t, pushAll)
		case taskNode:
			r.runNode(t, pushAll)
		}
	}
	return nil
}

func (r *renderer) runInline(t renderTask, pushAll func([]renderTask)) {
	n := t.node
	tasks := make([]renderTask, 0, len(n.content)*2)
	for _, it := range n.content {
		if it.elem == nil {
			tasks = append(tasks, renderTask{kind: taskLiteral, text: formatText(it.text)})
			continue
		}
		c := it.elem
		if tag := inlineTag(c.name); tag != "" {
			class := ""
			if c.name == "style" {
				class = ` class="fb2-style"`
			}
			tasks = append(tasks,
				renderTask{kind: taskLiteral, text: "<" + tag + class + ">"},
				renderTask{kind: taskInline, node: c, depth: t.depth + 1},
				renderTask{kind: taskLiteral, text: "</" + tag + ">"},
			)
			continue
		}
		switch c.name {
		case "a":
			open, closeTag := linkTags(c)
			if open != "" {
				tasks = append(tasks,
					renderTask{kind: taskLiteral, text: open},
					renderTask{kind: taskInline, node: c, depth: t.depth + 1},
					renderTask{kind: taskLiteral, text: closeTag},
				)
			} else {
				tasks = append(tasks, renderTask{kind: taskInline, node: c, depth: t.depth + 1})
			}
		case "image":
			tasks = append(tasks, renderTask{kind: taskNode, node: c, depth: t.depth + 1})
		default:
			tasks = append(tasks, renderTask{kind: taskNode, node: c, level: 0, depth: t.depth + 1})
		}
	}
	pushAll(tasks)
}

func (r *renderer) runTitle(t renderTask, pushAll func([]renderTask)) {
	n := t.node
	level := t.level
	if level < 1 {
		level = 1
	}
	if level > 6 {
		level = 6
	}
	tag := fmt.Sprintf("h%d", level)
	r.sb.WriteString("<" + tag + ` class="fb2-title">`)

	tasks := make([]renderTask, 0, len(n.children())*2+1)
	first := true
	for _, c := range n.children() {
		if c.name == "p" || c.name == "subtitle" {
			if !first {
				tasks = append(tasks, renderTask{kind: taskLiteral, text: "<br/>"})
			}
			tasks = append(tasks, renderTask{kind: taskInline, node: c, depth: t.depth + 1})
			first = false
		}
	}
	if first {
		// Нет вложенных <p> — берём весь текст.
		if s := strings.TrimSpace(n.plainText()); s != "" {
			tasks = append(tasks, renderTask{kind: taskLiteral, text: html.EscapeString(s)})
		}
	}
	tasks = append(tasks, renderTask{kind: taskLiteral, text: "</" + tag + ">"})
	pushAll(tasks)
}

func (r *renderer) runNode(t renderTask, pushAll func([]renderTask)) {
	n := t.node
	switch n.name {
	case "section":
		title := sectionTitle(n)
		id := n.attrs["id"]
		if title != "" {
			if id == "" {
				id = fmt.Sprintf("sec-%d", len(*r.toc)+1)
			}
			*r.toc = append(*r.toc, TOCItem{ID: id, Title: title, Level: t.level})
			r.sb.WriteString(`<section class="fb2-section" id="` + escapeAttr(id) + `">`)
		} else {
			r.sb.WriteString(`<section class="fb2-section">`)
		}
		tasks := make([]renderTask, 0, len(n.content)+1)
		firstTitleSeen := false
		for _, it := range n.content {
			if it.elem == nil {
				continue
			}
			c := it.elem
			if !firstTitleSeen && c.name == "title" {
				tasks = append(tasks, renderTask{kind: taskTitle, node: c, level: t.level + 2, depth: t.depth + 1})
				firstTitleSeen = true
				continue
			}
			tasks = append(tasks, renderTask{kind: taskNode, node: c, level: t.level + 1, depth: t.depth + 1})
		}
		tasks = append(tasks, renderTask{kind: taskLiteral, text: "</section>"})
		pushAll(tasks)
	case "title":
		pushAll([]renderTask{{kind: taskTitle, node: n, level: t.level + 2, depth: t.depth}})
	case "subtitle":
		r.sb.WriteString(`<p class="fb2-subtitle">`)
		pushAll([]renderTask{
			{kind: taskInline, node: n, depth: t.depth},
			{kind: taskLiteral, text: "</p>"},
		})
	case "p":
		r.sb.WriteString("<p>")
		pushAll([]renderTask{
			{kind: taskInline, node: n, depth: t.depth},
			{kind: taskLiteral, text: "</p>"},
		})
	case "empty-line":
		r.sb.WriteString(`<p class="fb2-empty"></p>`)
	case "image":
		r.renderImage(n)
	case "epigraph":
		r.sb.WriteString(`<blockquote class="fb2-epigraph">`)
		tasks := make([]renderTask, 0, len(n.children())+1)
		for _, c := range n.children() {
			tasks = append(tasks, renderTask{kind: taskNode, node: c, level: t.level, depth: t.depth + 1})
		}
		tasks = append(tasks, renderTask{kind: taskLiteral, text: "</blockquote>"})
		pushAll(tasks)
	case "cite":
		r.sb.WriteString(`<blockquote class="fb2-cite">`)
		tasks := make([]renderTask, 0, len(n.children())+1)
		for _, c := range n.children() {
			tasks = append(tasks, renderTask{kind: taskNode, node: c, level: t.level, depth: t.depth + 1})
		}
		tasks = append(tasks, renderTask{kind: taskLiteral, text: "</blockquote>"})
		pushAll(tasks)
	case "poem":
		r.sb.WriteString(`<div class="fb2-poem">`)
		tasks := make([]renderTask, 0, len(n.children())+1)
		for _, c := range n.children() {
			if c.name == "title" {
				tasks = append(tasks, renderTask{kind: taskTitle, node: c, level: 3, depth: t.depth + 1})
				continue
			}
			tasks = append(tasks, renderTask{kind: taskNode, node: c, level: 0, depth: t.depth + 1})
		}
		tasks = append(tasks, renderTask{kind: taskLiteral, text: "</div>"})
		pushAll(tasks)
	case "stanza":
		r.sb.WriteString(`<div class="fb2-stanza">`)
		tasks := make([]renderTask, 0, len(n.children())*3+1)
		for _, c := range n.children() {
			switch c.name {
			case "v":
				tasks = append(tasks,
					renderTask{kind: taskLiteral, text: `<p class="fb2-v">`},
					renderTask{kind: taskInline, node: c, depth: t.depth + 1},
					renderTask{kind: taskLiteral, text: "</p>"},
				)
			case "title":
				tasks = append(tasks, renderTask{kind: taskTitle, node: c, level: 4, depth: t.depth + 1})
			default:
				tasks = append(tasks, renderTask{kind: taskNode, node: c, level: 0, depth: t.depth + 1})
			}
		}
		tasks = append(tasks, renderTask{kind: taskLiteral, text: "</div>"})
		pushAll(tasks)
	case "text-author":
		r.sb.WriteString(`<p class="fb2-author">`)
		pushAll([]renderTask{
			{kind: taskInline, node: n, depth: t.depth},
			{kind: taskLiteral, text: "</p>"},
		})
	case "date":
		r.sb.WriteString(`<p class="fb2-date">`)
		pushAll([]renderTask{
			{kind: taskInline, node: n, depth: t.depth},
			{kind: taskLiteral, text: "</p>"},
		})
	case "table":
		tasks := make([]renderTask, 0, len(n.children())*4+1)
		tasks = append(tasks, renderTask{kind: taskLiteral, text: `<table class="fb2-table">`})
		for _, row := range n.children() {
			if row.name != "tr" {
				continue
			}
			tasks = append(tasks, renderTask{kind: taskLiteral, text: "<tr>"})
			for _, cell := range row.children() {
				if cell.name != "td" && cell.name != "th" {
					continue
				}
				tag := cell.name
				tasks = append(tasks, renderTask{kind: taskLiteral, text: "<" + tag + ">"})
				if hasElems(cell) {
					tasks = append(tasks, renderTask{kind: taskInline, node: cell, depth: t.depth + 2})
				} else {
					tasks = append(tasks, renderTask{
						kind: taskLiteral,
						text: html.EscapeString(strings.TrimSpace(cell.plainText())),
					})
				}
				tasks = append(tasks, renderTask{kind: taskLiteral, text: "</" + tag + ">"})
			}
			tasks = append(tasks, renderTask{kind: taskLiteral, text: "</tr>"})
		}
		tasks = append(tasks, renderTask{kind: taskLiteral, text: "</table>"})
		pushAll(tasks)
	default:
		// Неизвестный контейнер: не теряем содержимое.
		if hasElems(n) {
			tasks := make([]renderTask, 0, len(n.children()))
			for _, c := range n.children() {
				tasks = append(tasks, renderTask{kind: taskNode, node: c, level: t.level, depth: t.depth + 1})
			}
			pushAll(tasks)
		} else if s := strings.TrimSpace(n.plainText()); s != "" {
			r.sb.WriteString("<p>" + html.EscapeString(s) + "</p>")
		}
	}
}

// sectionTitle извлекает текст заголовка секции (первый <title>).
func sectionTitle(n *node) string {
	for _, c := range n.children() {
		if c.name == "title" {
			return strings.TrimSpace(c.plainText())
		}
	}
	return ""
}

// renderImage рендерит <image l:href="#id">.
func (r *renderer) renderImage(n *node) {
	ref := strings.TrimSpace(n.attrs["href"])
	ref = strings.TrimPrefix(ref, "#")
	if ref == "" {
		return
	}
	src := ""
	if r.opt.ImageURL != nil {
		src = r.opt.ImageURL(ref)
	} else if b, ok := r.d.bin[ref]; ok {
		mt := b.mediaType
		if mt == "" {
			mt = "image/jpeg"
		}
		src = "data:" + mt + ";base64," + b.data
	}
	if src == "" {
		return
	}
	r.sb.WriteString(`<img class="fb2-image" src="` + escapeAttr(src) + `" alt="" loading="lazy"/>`)
}

// inlineTag возвращает имя HTML-тега для инлайн-элемента или "".
func inlineTag(name string) string {
	switch name {
	case "strong":
		return "strong"
	case "emphasis":
		return "em"
	case "sup":
		return "sup"
	case "sub":
		return "sub"
	case "code":
		return "code"
	case "strikethrough":
		return "s"
	case "style":
		return "span"
	default:
		return ""
	}
}

// linkTags возвращает открывающий и закрывающий теги для <a>.
// Сноски (type="note") — как внутренние ссылки.
func linkTags(n *node) (open, closeTag string) {
	href := strings.TrimSpace(n.attrs["href"])
	kind := strings.ToLower(n.attrs["type"])
	if strings.HasPrefix(href, "#") {
		target := strings.TrimPrefix(href, "#")
		cls := "fb2-link"
		if kind == "note" {
			cls = "fb2-note-ref"
		}
		return `<a class="` + cls + `" href="#` + escapeAttr(target) + `">`, "</a>"
	}
	if strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "https://") {
		return `<a class="fb2-link" href="` + escapeAttr(href) + `" rel="noopener noreferrer" target="_blank">`, "</a>"
	}
	return "", ""
}

// renderNotes рендерит блок примечаний (<body name="notes">).
func (r *renderer) renderNotes(n *node) error {
	type noteRef struct {
		id   string
		html string
	}
	var notes []noteRef
	for _, c := range n.children() {
		if c.name != "section" {
			continue
		}
		id := c.attrs["id"]
		var body strings.Builder
		sub := &renderer{sb: &body, d: r.d, opt: r.opt, toc: r.toc}
		var tasks []renderTask
		for _, it := range c.content {
			if it.elem == nil {
				continue
			}
			// Пропускаем <title> (это номер примечания).
			if it.elem.name == "title" {
				continue
			}
			tasks = append(tasks, renderTask{kind: taskNode, node: it.elem, depth: 1})
		}
		if err := sub.run(tasks); err != nil {
			return err
		}
		notes = append(notes, noteRef{id: id, html: body.String()})
	}
	if len(notes) == 0 {
		return nil
	}
	sort.SliceStable(notes, func(i, j int) bool { return notes[i].id < notes[j].id })

	r.sb.WriteString(`<section class="fb2-notes"><h2 class="fb2-title">Примечания</h2>`)
	for _, nt := range notes {
		if nt.id == "" {
			continue
		}
		r.sb.WriteString(`<aside class="fb2-note" id="` + escapeAttr(nt.id) + `">`)
		r.sb.WriteString(nt.html)
		r.sb.WriteString(`</aside>`)
	}
	r.sb.WriteString(`</section>`)
	return nil
}

func hasElems(n *node) bool {
	for _, it := range n.content {
		if it.elem != nil {
			return true
		}
	}
	return false
}

func formatText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\n", " ")
	return html.EscapeString(s)
}

func escapeAttr(s string) string {
	return html.EscapeString(s)
}
