package docsgen

import (
	"archive/zip"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// bookUUID — постоянный идентификатор книги: при обновлении файла
// читалки считают его той же книгой, а не новой.
const bookUUID = "urn:uuid:3f4d0c9a-7b2e-4e51-9a10-6e2b0e4d5c8f"

// epubBook — собранная книга.
type epubBook struct {
	Title    string
	Lang     string
	Chapters []epubChapter
	Images   []epubImage
}

// epubChapter — глава книги (один документ).
type epubChapter struct {
	ID    string
	File  string
	Title string
	Body  string
	Subs  []epubHeading
}

// epubHeading — подзаголовок главы для оглавления.
type epubHeading struct {
	ID   string
	Text string
}

// epubImage — картинка внутри книги.
type epubImage struct {
	ID    string
	File  string
	Media string
	Data  []byte
}

// styleCSS — оформление книги: читалка подставляет свои темы, но
// таблицы и блоки кода без этих правил выглядят нечитаемо.
const styleCSS = `body { margin: 0 4%; line-height: 1.55; }
h1 { font-size: 1.45em; line-height: 1.25; margin: 1.4em 0 .6em; }
h2 { font-size: 1.2em; line-height: 1.3; margin: 1.2em 0 .5em; }
h3 { font-size: 1.05em; margin: 1em 0 .4em; }
p { margin: .6em 0; }
ul, ol { padding-left: 1.4em; }
li { margin: .3em 0; }
code { font-family: monospace; font-size: .92em; }
pre { overflow-wrap: anywhere; white-space: pre-wrap; padding: 8px 10px; border: 1px solid #ccc; border-radius: 4px; }
blockquote { margin: .8em 0; padding-left: 1em; border-left: 3px solid #ccc; }
table { border-collapse: collapse; width: 100%; margin: .8em 0; }
th, td { border: 1px solid #ccc; padding: 4px 6px; vertical-align: top; text-align: left; }
img { max-width: 100%; height: auto; }
hr { border: 0; border-top: 1px solid #ccc; margin: 1.2em 0; }
`

// writeEPUB записывает книгу в файл формата EPUB 3 (с toc.ncx для
// читалок, которые понимают только EPUB 2).
func writeEPUB(out string, book *epubBook) error {
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	tmp := out + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	zw := zip.NewWriter(f)

	// mimetype обязан идти первым и без сжатия — иначе читалки
	// не опознают файл как EPUB.
	mt, err := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	if err != nil {
		return err
	}
	if _, err := mt.Write([]byte("application/epub+zip")); err != nil {
		return err
	}
	write := func(name, content string) error {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
		if err != nil {
			return err
		}
		_, err = w.Write([]byte(content))
		return err
	}
	writeBytes := func(name string, content []byte) error {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
		if err != nil {
			return err
		}
		_, err = w.Write(content)
		return err
	}

	files := []struct {
		name    string
		content string
	}{
		{"META-INF/container.xml", containerXML},
		{"OEBPS/content.opf", book.opf()},
		{"OEBPS/nav.xhtml", book.navXHTML()},
		{"OEBPS/toc.ncx", book.ncx()},
		{"OEBPS/style.css", styleCSS},
	}
	for _, file := range files {
		if err := write(file.name, file.content); err != nil {
			return err
		}
	}
	for _, ch := range book.Chapters {
		if err := write("OEBPS/"+ch.File, book.chapterXHTML(ch)); err != nil {
			return err
		}
	}
	for _, img := range book.Images {
		if err := writeBytes("OEBPS/"+img.File, img.Data); err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, out)
}

// containerXML указывает читалке, где лежит описание книги.
const containerXML = `<?xml version="1.0" encoding="utf-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles>
    <rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/>
  </rootfiles>
</container>
`

// opf — описание книги: метаданные, состав и порядок чтения.
func (b *epubBook) opf() string {
	var sb strings.Builder
	sb.WriteString(xmlHeader)
	sb.WriteString(`<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="pub-id" xml:lang="` + esc(b.Lang) + `">` + "\n")
	sb.WriteString("  <metadata xmlns:dc=\"http://purl.org/dc/elements/1.1/\">\n")
	sb.WriteString("    <dc:identifier id=\"pub-id\">" + bookUUID + "</dc:identifier>\n")
	sb.WriteString("    <dc:title>" + esc(b.Title) + "</dc:title>\n")
	sb.WriteString("    <dc:language>" + esc(b.Lang) + "</dc:language>\n")
	sb.WriteString("    <dc:creator>EOPDS</dc:creator>\n")
	sb.WriteString("    <meta property=\"dcterms:modified\">" + time.Now().UTC().Format("2006-01-02T15:04:05Z") + "</meta>\n")
	sb.WriteString("  </metadata>\n  <manifest>\n")
	sb.WriteString("    <item id=\"nav\" href=\"nav.xhtml\" media-type=\"application/xhtml+xml\" properties=\"nav\"/>\n")
	sb.WriteString("    <item id=\"ncx\" href=\"toc.ncx\" media-type=\"application/x-dtbncx+xml\"/>\n")
	sb.WriteString("    <item id=\"css\" href=\"style.css\" media-type=\"text/css\"/>\n")
	for _, ch := range b.Chapters {
		sb.WriteString("    <item id=\"" + esc(ch.ID) + "\" href=\"" + esc(ch.File) + "\" media-type=\"application/xhtml+xml\"/>\n")
	}
	for _, img := range b.Images {
		sb.WriteString("    <item id=\"" + esc(img.ID) + "\" href=\"" + esc(img.File) + "\" media-type=\"" + esc(img.Media) + "\"/>\n")
	}
	sb.WriteString("  </manifest>\n  <spine toc=\"ncx\">\n")
	for _, ch := range b.Chapters {
		sb.WriteString("    <itemref idref=\"" + esc(ch.ID) + "\"/>\n")
	}
	sb.WriteString("  </spine>\n</package>\n")
	return sb.String()
}

// navXHTML — оглавление EPUB 3.
func (b *epubBook) navXHTML() string {
	var sb strings.Builder
	sb.WriteString(xmlHeader)
	sb.WriteString("<!DOCTYPE html>\n")
	sb.WriteString(`<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" xml:lang="` + esc(b.Lang) + `" lang="` + esc(b.Lang) + `">` + "\n")
	sb.WriteString("<head>\n  <meta charset=\"utf-8\"/>\n  <title>" + esc(b.Title) + "</title>\n  <link rel=\"stylesheet\" type=\"text/css\" href=\"style.css\"/>\n</head>\n<body>\n")
	sb.WriteString("  <nav epub:type=\"toc\" id=\"toc\">\n    <h1>" + esc(b.Title) + "</h1>\n    <ol>\n")
	for _, ch := range b.Chapters {
		sb.WriteString("      <li><a href=\"" + esc(ch.File) + "\">" + esc(ch.Title) + "</a>")
		if len(ch.Subs) > 0 {
			sb.WriteString("\n        <ol>\n")
			for _, sub := range ch.Subs {
				sb.WriteString("          <li><a href=\"" + esc(ch.File) + "#" + esc(sub.ID) + "\">" + esc(sub.Text) + "</a></li>\n")
			}
			sb.WriteString("        </ol>\n      ")
		}
		sb.WriteString("</li>\n")
	}
	sb.WriteString("    </ol>\n  </nav>\n</body>\n</html>\n")
	return sb.String()
}

// ncx — то же оглавление для читалок, которые знают только EPUB 2.
func (b *epubBook) ncx() string {
	var sb strings.Builder
	sb.WriteString(xmlHeader)
	sb.WriteString(`<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1" xml:lang="` + esc(b.Lang) + `">` + "\n")
	sb.WriteString("  <head>\n    <meta name=\"dtb:uid\" content=\"" + bookUUID + "\"/>\n    <meta name=\"dtb:depth\" content=\"2\"/>\n  </head>\n")
	sb.WriteString("  <docTitle><text>" + esc(b.Title) + "</text></docTitle>\n  <navMap>\n")
	order := 0
	for _, ch := range b.Chapters {
		order++
		sb.WriteString(fmt.Sprintf("    <navPoint id=\"np-%d\" playOrder=\"%d\">\n", order, order))
		sb.WriteString("      <navLabel><text>" + esc(ch.Title) + "</text></navLabel>\n")
		sb.WriteString("      <content src=\"" + esc(ch.File) + "\"/>\n")
		for _, sub := range ch.Subs {
			order++
			sb.WriteString(fmt.Sprintf("      <navPoint id=\"np-%d\" playOrder=\"%d\">\n", order, order))
			sb.WriteString("        <navLabel><text>" + esc(sub.Text) + "</text></navLabel>\n")
			sb.WriteString("        <content src=\"" + esc(ch.File) + "#" + esc(sub.ID) + "\"/>\n")
			sb.WriteString("      </navPoint>\n")
		}
		sb.WriteString("    </navPoint>\n")
	}
	sb.WriteString("  </navMap>\n</ncx>\n")
	return sb.String()
}

// chapterXHTML оборачивает тело главы в документ XHTML.
func (b *epubBook) chapterXHTML(ch epubChapter) string {
	var sb strings.Builder
	sb.WriteString(xmlHeader)
	sb.WriteString("<!DOCTYPE html>\n")
	sb.WriteString(`<html xmlns="http://www.w3.org/1999/xhtml" xml:lang="` + esc(b.Lang) + `" lang="` + esc(b.Lang) + `">` + "\n")
	sb.WriteString("<head>\n  <meta charset=\"utf-8\"/>\n  <title>" + esc(ch.Title) + "</title>\n  <link rel=\"stylesheet\" type=\"text/css\" href=\"style.css\"/>\n</head>\n<body>\n")
	sb.WriteString(ch.Body)
	sb.WriteString("\n</body>\n</html>\n")
	return sb.String()
}

const xmlHeader = "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n"

// esc экранирует текст и значения атрибутов для XML.
func esc(s string) string { return html.EscapeString(s) }
