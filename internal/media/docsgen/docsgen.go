// Package docsgen собирает документацию проекта в один файл EPUB.
//
// Документация репозитория хранится в markdown (docs/*.md, README_RUS.md),
// а читалка EOPDS открывает только fb2, epub, pdf и djvu. Для демостенда
// документация собирается в одну книгу «Руководство EOPDS»: глава на
// каждый документ, встроенные картинки и общее оглавление.
package docsgen

import (
	"bytes"
	"errors"
	"fmt"
	"image/png"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer/html"
	"golang.org/x/image/webp"
)

// defaultTitle — название книги, если оно не задано.
const defaultTitle = "Руководство EOPDS"

// repoBlobURL — адрес файла репозитория на GitHub. Нужен для ссылок на то,
// что в книгу не входит (compose-файлы, примеры конфигурации): в EPUB
// относительный путь к ним не работает.
const repoBlobURL = "https://github.com/iAHTOH/eopds/blob/dev/"

// Options описывает сборку книги.
type Options struct {
	// SrcDir — каталог документации (docs).
	SrcDir string
	// RootDir — корень репозитория: из него берутся README_RUS.md,
	// SECURITY.md и картинки (docs/img). Пусто — родитель SrcDir.
	RootDir string
	// Out — путь к создаваемому файлу .epub.
	Out string
	// Title — название книги. Пусто — «Руководство EOPDS».
	Title string
	// Lang — язык книги. Пусто — «ru».
	Lang string
}

// Build собирает книгу из документации и записывает её в opts.Out.
func Build(opts Options) error {
	if strings.TrimSpace(opts.SrcDir) == "" {
		return errors.New("docsgen: не задан каталог документации")
	}
	if strings.TrimSpace(opts.Out) == "" {
		return errors.New("docsgen: не задан путь к файлу EPUB")
	}
	srcDir, err := filepath.Abs(opts.SrcDir)
	if err != nil {
		return err
	}
	root := opts.RootDir
	if strings.TrimSpace(root) == "" {
		root = filepath.Dir(srcDir)
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return err
	}
	if opts.Title == "" {
		opts.Title = defaultTitle
	}
	if opts.Lang == "" {
		opts.Lang = "ru"
	}
	book, err := collect(root, srcDir, opts.Title, opts.Lang)
	if err != nil {
		return err
	}
	return writeEPUB(opts.Out, book)
}

// collect читает markdown-файлы и превращает их в главы книги.
func collect(root, srcDir, title, lang string) (*epubBook, error) {
	files, err := chapterFiles(root, srcDir)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("docsgen: в %s нет markdown-документов", srcDir)
	}
	// Путь от корня репозитория -> id главы (нужен для внутренних ссылок).
	ids := make(map[string]string, len(files))
	for i, f := range files {
		ids[f] = fmt.Sprintf("ch-%02d", i+1)
	}
	assets := newAssets(root, srcDir)
	book := &epubBook{Title: title, Lang: lang}
	for _, f := range files {
		ch, err := convertChapter(root, srcDir, f, ids, assets)
		if err != nil {
			return nil, err
		}
		book.Chapters = append(book.Chapters, ch)
	}
	book.Images = assets.images
	return book, nil
}

// chapterFiles возвращает главы в порядке чтения.
//
// Сначала идёт README_RUS.md (витрина проекта с картинками), затем
// содержание docs/README.md и документы в том порядке, в каком на них
// ссылается содержание, затем SECURITY.md и остальные файлы по алфавиту.
func chapterFiles(root, srcDir string) ([]string, error) {
	var out []string
	seen := make(map[string]bool)
	add := func(rel string) {
		rel = filepath.ToSlash(path.Clean(rel))
		if rel == "." || strings.HasPrefix(rel, "..") || seen[rel] {
			return
		}
		if st, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil || st.IsDir() {
			return
		}
		seen[rel] = true
		out = append(out, rel)
	}
	relOf := func(abs string) string {
		rel, err := filepath.Rel(root, abs)
		if err != nil {
			return ""
		}
		return filepath.ToSlash(rel)
	}

	srcRel := relOf(srcDir)
	add("README_RUS.md")
	summary := path.Join(srcRel, "README.md")
	add(summary)

	// Ссылки из содержания задают порядок глав.
	if raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(summary))); err == nil {
		for _, target := range markdownLinks(raw) {
			if schemeRe.MatchString(target) {
				continue
			}
			if i := strings.IndexByte(target, '#'); i >= 0 {
				target = target[:i]
			}
			if !strings.HasSuffix(strings.ToLower(target), ".md") {
				continue
			}
			add(path.Join(srcRel, target))
		}
	}
	add("SECURITY.md")

	// Догоняем документы, на которые ссылаются главы, но которых нет ни в
	// содержании, ни в docs (например, README.md из README_RUS.md): иначе
	// в книге останутся ссылки в никуда.
	for i := 0; i < len(out); i++ {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(out[i])))
		if err != nil {
			continue
		}
		for _, target := range markdownLinks(raw) {
			if schemeRe.MatchString(target) {
				continue
			}
			if j := strings.IndexByte(target, '#'); j >= 0 {
				target = target[:j]
			}
			if !strings.HasSuffix(strings.ToLower(target), ".md") {
				continue
			}
			add(path.Join(path.Dir(out[i]), target))
		}
	}

	// Остальные документы (например, те, на которые содержание не ссылается).
	var rest []string
	err := filepath.WalkDir(srcDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.EqualFold(filepath.Ext(p), ".md") {
			return nil
		}
		if rel := relOf(p); rel != "" {
			rest = append(rest, rel)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(rest)
	for _, f := range rest {
		add(f)
	}
	return out, nil
}

// markdownLinks вытаскивает адреса ссылок вида [текст](адрес) из markdown.
func markdownLinks(src []byte) []string {
	var out []string
	for _, m := range linkRe.FindAllSubmatch(src, -1) {
		out = append(out, strings.TrimSpace(string(m[1])))
	}
	return out
}

var (
	linkRe = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	// schemeRe — ссылка с протоколом (http:, mailto:, ...).
	schemeRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)
	// attrRe — атрибуты href/src в готовом XHTML.
	attrRe = regexp.MustCompile(`\b(href|src)="([^"]*)"`)
	// voidTagRe — одиночные теги raw HTML, которым нужен «/» в XHTML.
	voidTagRe = regexp.MustCompile(`(?i)<(img|br|hr)((?:\s[^<>]*?)?)\s*/?>`)
	// h2Re — подзаголовки главы (для оглавления).
	h2Re = regexp.MustCompile(`(?s)<h2>(.*?)</h2>`)
	// tagRe — любой тег (чтобы получить текст заголовка).
	tagRe = regexp.MustCompile(`(?s)<[^>]*>`)
	// h1Re — заголовок главы.
	h1Re = regexp.MustCompile(`(?s)<h1[^>]*>(.*?)</h1>`)
)

// md — конвертер markdown в XHTML.
//
// Unsafe включён ради картинок, вставленных в документацию обычным
// HTML: строки README_RUS.md собирают иллюстрации в таблицу.
var md = goldmark.New(
	goldmark.WithExtensions(extension.Table, extension.Strikethrough,
		extension.Linkify, extension.TaskList),
	goldmark.WithRendererOptions(html.WithXHTML(), html.WithUnsafe()),
)

// convertChapter превращает один документ в главу книги: текст, картинки
// и оглавление.
func convertChapter(root, srcDir, rel string, ids map[string]string, assets *assets) (epubChapter, error) {
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return epubChapter{}, err
	}
	var buf bytes.Buffer
	if err := md.Convert(raw, &buf); err != nil {
		return epubChapter{}, fmt.Errorf("docsgen: %s: %w", rel, err)
	}
	body, title := chapterHeading(buf.String(), rel)
	body = normalizeVoidTags(body)
	body = rewriteAttrs(body, rel, ids, assets)
	body, subs := numberHeadings(body)
	return epubChapter{
		ID:    ids[rel],
		File:  ids[rel] + ".xhtml",
		Title: title,
		Body:  body,
		Subs:  subs,
	}, nil
}

// chapterHeading достаёт заголовок главы из первого h1 (или из имени файла).
func chapterHeading(body, rel string) (string, string) {
	if m := h1Re.FindStringSubmatch(body); m != nil {
		if title := strings.TrimSpace(stripTags(m[1])); title != "" {
			return body, title
		}
	}
	return body, strings.TrimSuffix(path.Base(rel), path.Ext(rel))
}

// stripTags убирает теги, оставляя текст (заголовок для оглавления).
func stripTags(s string) string {
	return strings.TrimSpace(tagRe.ReplaceAllString(s, ""))
}

// normalizeVoidTags закрывает одиночные теги raw HTML: без этого глава
// не является корректным XML и читалка её не откроет.
func normalizeVoidTags(s string) string {
	return voidTagRe.ReplaceAllString(s, "<$1$2 />")
}

// rewriteAttrs переписывает ссылки и картинки главы: локальные документы
// становятся переходами внутри книги, иллюстрации — встроенными файлами.
func rewriteAttrs(body, chapterRel string, ids map[string]string, assets *assets) string {
	return attrRe.ReplaceAllStringFunc(body, func(m string) string {
		sub := attrRe.FindStringSubmatch(m)
		attr, value := sub[1], sub[2]
		if value == "" || strings.HasPrefix(value, "#") || schemeRe.MatchString(value) {
			return m
		}
		target, anchor := value, ""
		if i := strings.IndexByte(value, '#'); i >= 0 {
			target, anchor = value[:i], value[i:]
		}
		if attr == "src" {
			if ref, ok := assets.add(chapterRel, target); ok {
				return `src="` + ref + `"`
			}
			return m
		}
		// Ссылка: документ внутри книги или встроенная картинка.
		if rel, ok := assets.resolve(chapterRel, target); ok {
			if id, isChapter := ids[rel]; isChapter {
				return `href="` + id + `.xhtml` + anchor + `"`
			}
			if ref, ok := assets.add(chapterRel, target); ok {
				return `href="` + ref + anchor + `"`
			}
			// Файл репозитория, которого нет в книге: ведём на GitHub.
			return `href="` + repoBlobURL + rel + anchor + `"`
		}
		return m
	})
}

// numberHeadings проставляет id подзаголовкам (для оглавления) и собирает
// список подглав главы.
func numberHeadings(body string) (string, []epubHeading) {
	var subs []epubHeading
	n := 0
	out := h2Re.ReplaceAllStringFunc(body, func(m string) string {
		n++
		inner := h2Re.FindStringSubmatch(m)[1]
		id := fmt.Sprintf("sec-%d", n)
		subs = append(subs, epubHeading{ID: id, Text: strings.TrimSpace(stripTags(inner))})
		return `<h2 id="` + id + `">` + inner + `</h2>`
	})
	return out, subs
}

// assets хранит картинки, встроенные в книгу.
type assets struct {
	root, srcDir string
	byPath       map[string]string // абсолютный путь -> путь внутри EPUB
	taken        map[string]bool   // занятые имена внутри EPUB
	images       []epubImage
}

func newAssets(root, srcDir string) *assets {
	return &assets{
		root:   root,
		srcDir: srcDir,
		byPath: make(map[string]string),
		taken:  make(map[string]bool),
	}
}

// resolve ищет объект, на который ссылается документ chapterRel: файл
// или каталог (например, ссылку на пакет в исходниках).
// Порядок поиска: от каталога документа, от корня репозитория, от docs.
func (a *assets) resolve(chapterRel, target string) (string, bool) {
	return a.find(chapterRel, target, true)
}

// resolveFile — то же, но только среди файлов (для картинок).
func (a *assets) resolveFile(chapterRel, target string) (string, bool) {
	return a.find(chapterRel, target, false)
}

// find перебирает возможные места файла и возвращает путь от корня.
func (a *assets) find(chapterRel, target string, allowDir bool) (string, bool) {
	if target == "" || strings.HasPrefix(target, "/") {
		return "", false
	}
	candidates := []string{
		path.Join(path.Dir(chapterRel), target),
		target,
		path.Join(relPath(a.root, a.srcDir), target),
	}
	for _, c := range candidates {
		c = path.Clean(filepath.ToSlash(c))
		if strings.HasPrefix(c, "..") {
			continue
		}
		abs := filepath.Join(a.root, filepath.FromSlash(c))
		if st, err := os.Stat(abs); err == nil && (allowDir || !st.IsDir()) {
			return c, true
		}
	}
	return "", false
}

// relPath возвращает путь каталога относительно корня.
func relPath(root, dir string) string {
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return ""
	}
	return filepath.ToSlash(rel)
}

// add встраивает файл в книгу и возвращает его путь внутри EPUB.
// Картинки webp переводятся в png: этот формат понимают все читалки EPUB.
func (a *assets) add(chapterRel, target string) (string, bool) {
	rel, ok := a.resolveFile(chapterRel, target)
	if !ok {
		return "", false
	}
	abs := filepath.Join(a.root, filepath.FromSlash(rel))
	if ref, done := a.byPath[abs]; done {
		return ref, ref != ""
	}
	data, ext, err := imageData(abs)
	if err != nil {
		a.byPath[abs] = ""
		return "", false
	}
	base := strings.TrimSuffix(path.Base(rel), path.Ext(rel))
	name := base + ext
	ref := "img/" + name
	for i := 2; a.taken[ref]; i++ {
		name = fmt.Sprintf("%s-%d%s", base, i, ext)
		ref = "img/" + name
	}
	a.taken[ref] = true
	a.byPath[abs] = ref
	a.images = append(a.images, epubImage{
		ID:    fmt.Sprintf("img-%d", len(a.images)+1),
		File:  ref,
		Media: imageMedia(ext),
		Data:  data,
	})
	return ref, true
}

// imageData читает картинку; webp декодируется и перекодируется в png.
// Остальные форматы EPUB (png, jpeg, gif) встраиваются как есть.
func imageData(abs string) ([]byte, string, error) {
	raw, err := os.ReadFile(abs)
	if err != nil {
		return nil, "", err
	}
	switch ext := strings.ToLower(filepath.Ext(abs)); ext {
	case ".webp":
		img, err := webp.Decode(bytes.NewReader(raw))
		if err != nil {
			return nil, "", err
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), ".png", nil
	case ".png", ".jpg", ".jpeg", ".gif":
		return raw, ext, nil
	default:
		// svg и прочее в книгу не тащим: читалки его показывают непредсказуемо.
		return nil, "", fmt.Errorf("docsgen: формат %s не поддерживается", ext)
	}
}

// imageMedia возвращает MIME-тип картинки по расширению файла.
func imageMedia(ext string) string {
	switch strings.ToLower(ext) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	default:
		return "application/octet-stream"
	}
}
