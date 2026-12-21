package docsgen

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/media/bookformat"
)

// repoRoot — корень репозитория относительно каталога пакета.
func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "docs", "README.md")); err != nil {
		t.Fatalf("не найден каталог документации в %s: %v", root, err)
	}
	return root
}

// buildRepoGuide собирает книгу из настоящей документации репозитория.
func buildRepoGuide(t *testing.T) (*zip.ReadCloser, map[string]string) {
	t.Helper()
	root := repoRoot(t)
	out := filepath.Join(t.TempDir(), "guide.epub")
	if err := Build(Options{SrcDir: filepath.Join(root, "docs"), RootDir: root, Out: out}); err != nil {
		t.Fatalf("Build: %v", err)
	}
	zr, err := zip.OpenReader(out)
	if err != nil {
		t.Fatalf("открытие EPUB: %v", err)
	}
	t.Cleanup(func() { _ = zr.Close() })
	files := make(map[string]string, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = string(data)
	}
	return zr, files
}

// TestEPUBLayout: файл должен быть корректным EPUB 3 — mimetype первым и
// без сжатия, container.xml, OPF со всеми файлами, которые есть в архиве.
func TestEPUBLayout(t *testing.T) {
	zr, files := buildRepoGuide(t)
	first := zr.File[0]
	if first.Name != "mimetype" || first.Method != zip.Store {
		t.Fatalf("mimetype должен идти первым и без сжатия: %q, метод %d", first.Name, first.Method)
	}
	if got := files["mimetype"]; got != "application/epub+zip" {
		t.Fatalf("mimetype = %q", got)
	}
	if !strings.Contains(files["META-INF/container.xml"], `full-path="OEBPS/content.opf"`) {
		t.Fatal("container.xml не указывает на OEBPS/content.opf")
	}
	opf := files["OEBPS/content.opf"]
	if !strings.Contains(opf, "<dc:title>"+defaultTitle+"</dc:title>") {
		t.Fatal("в OPF нет названия книги")
	}
	// Все файлы из манифеста должны быть в архиве — иначе читалка
	// покажет ошибку вместо главы.
	items := regexp.MustCompile(`<item [^>]*href="([^"]+)"`).FindAllStringSubmatch(opf, -1)
	if len(items) < 5 {
		t.Fatalf("в манифесте всего %d файлов", len(items))
	}
	for _, m := range items {
		if _, ok := files["OEBPS/"+m[1]]; !ok {
			t.Fatalf("файла %q из манифеста нет в архиве", m[1])
		}
	}
}

// TestEPUBXMLWellFormed: главы читалка разбирает как XML, поэтому все
// документы книги обязаны быть well-formed.
func TestEPUBXMLWellFormed(t *testing.T) {
	_, files := buildRepoGuide(t)
	for name, content := range files {
		switch {
		case strings.HasSuffix(name, ".xhtml"), strings.HasSuffix(name, ".opf"),
			strings.HasSuffix(name, ".ncx"), strings.HasSuffix(name, ".xml"):
		default:
			continue
		}
		dec := xml.NewDecoder(strings.NewReader(content))
		for {
			if _, err := dec.Token(); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("%s не является корректным XML: %v", name, err)
			}
		}
	}
}

// TestEPUBChaptersCoverDocs: в книгу попадает каждый документ — из docs,
// из README_RUS.md, README.md и SECURITY.md, и у каждого есть заголовок.
func TestEPUBChaptersCoverDocs(t *testing.T) {
	root := repoRoot(t)
	_, files := buildRepoGuide(t)

	var chapters []string
	for name := range files {
		if strings.HasPrefix(name, "OEBPS/ch-") {
			chapters = append(chapters, name)
		}
	}
	sort.Strings(chapters)

	// Ожидаемое число: все .md в docs плюс документы из корня.
	want := 0
	err := filepath.WalkDir(filepath.Join(root, "docs"), func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".md") {
			want++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"README_RUS.md", "README.md", "SECURITY.md"} {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			want++
		}
	}
	if len(chapters) != want {
		t.Fatalf("глав в книге %d, документов в репозитории %d", len(chapters), want)
	}
	for _, name := range chapters {
		if !regexp.MustCompile(`<h1[^>]*>.+</h1>`).MatchString(files[name]) {
			t.Fatalf("в главе %s нет заголовка", name)
		}
	}
}

// TestEPUBChapterOrder: книга начинается с витрины проекта и содержания.
func TestEPUBChapterOrder(t *testing.T) {
	_, files := buildRepoGuide(t)
	titles := []string{
		chapterTitle(t, files["OEBPS/ch-01.xhtml"]),
		chapterTitle(t, files["OEBPS/ch-02.xhtml"]),
	}
	if !strings.Contains(titles[0], "EOPDS") || !strings.Contains(titles[1], "Документация EOPDS") {
		t.Fatalf("первые главы книги: %q", titles)
	}
}

// chapterTitle возвращает текст первого h1 главы.
func chapterTitle(t *testing.T, xhtml string) string {
	t.Helper()
	m := h1Re.FindStringSubmatch(xhtml)
	if m == nil {
		return ""
	}
	return stripTags(m[1])
}

// TestEPUBLinksRewritten: ссылки на документы становятся переходами внутри
// книги, картинки — встроенными файлами, а не ссылками в никуда.
func TestEPUBLinksRewritten(t *testing.T) {
	_, files := buildRepoGuide(t)
	imgRe := regexp.MustCompile(`<img[^>]*src="([^"]+)"`)
	hrefRe := regexp.MustCompile(`href="([^"]+)"`)
	images := 0
	for name, content := range files {
		if !strings.HasPrefix(name, "OEBPS/ch-") {
			continue
		}
		for _, m := range hrefRe.FindAllStringSubmatch(content, -1) {
			href := m[1]
			if strings.HasPrefix(href, "http") || strings.HasPrefix(href, "#") {
				continue
			}
			if strings.HasSuffix(href, ".md") {
				t.Fatalf("%s: осталась ссылка на markdown: %s", name, href)
			}
			target, _, _ := strings.Cut(href, "#")
			if _, ok := files["OEBPS/"+target]; !ok {
				t.Fatalf("%s: ссылка на отсутствующий файл %s", name, href)
			}
		}
		for _, m := range imgRe.FindAllStringSubmatch(content, -1) {
			images++
			if _, ok := files["OEBPS/"+m[1]]; !ok {
				t.Fatalf("%s: картинки %s нет в книге", name, m[1])
			}
		}
	}
	if images == 0 {
		t.Fatal("в книге нет ни одной картинки")
	}
}

// TestEPUBImagesArePNG: картинки документации хранятся в webp, а EPUB
// должен содержать png — webp понимают не все читалки.
func TestEPUBImagesArePNG(t *testing.T) {
	_, files := buildRepoGuide(t)
	found := map[string]bool{}
	for name, content := range files {
		if !strings.HasPrefix(name, "OEBPS/img/") {
			continue
		}
		if !strings.HasSuffix(name, ".png") {
			t.Fatalf("картинка %s не в png", name)
		}
		if _, err := png.DecodeConfig(strings.NewReader(content)); err != nil {
			t.Fatalf("%s не декодируется как png: %v", name, err)
		}
		found[filepath.Base(name)] = true
	}
	for _, want := range []string{"catalog-mobile.png", "book-mobile.png", "reader-mobile.png"} {
		if !found[want] {
			t.Fatalf("картинка %s не встроена в книгу", want)
		}
	}
	// Иллюстрации должны быть видны в первой главе (витрина проекта).
	if !strings.Contains(files["OEBPS/ch-01.xhtml"], `src="img/catalog-mobile.png"`) {
		t.Fatal("в главе README_RUS.md нет встроенных картинок")
	}
}

// TestEPUBTOC: оглавление должно перечислять все главы.
func TestEPUBTOC(t *testing.T) {
	_, files := buildRepoGuide(t)
	nav := files["OEBPS/nav.xhtml"]
	ncx := files["OEBPS/toc.ncx"]
	chapters := 0
	for name := range files {
		if strings.HasPrefix(name, "OEBPS/ch-") {
			chapters++
			href := strings.TrimPrefix(name, "OEBPS/")
			if !strings.Contains(nav, `href="`+href+`"`) {
				t.Fatalf("в nav.xhtml нет главы %s", href)
			}
			if !strings.Contains(ncx, `src="`+href+`"`) {
				t.Fatalf("в toc.ncx нет главы %s", href)
			}
		}
	}
	if chapters == 0 {
		t.Fatal("в книге нет глав")
	}
}

// TestEPUBReadableByBookformat: книгу должен принимать собственный
// парсер EOPDS — тот же, что читает метаданные при сканировании.
func TestEPUBReadableByBookformat(t *testing.T) {
	root := repoRoot(t)
	out := filepath.Join(t.TempDir(), "guide.epub")
	if err := Build(Options{SrcDir: filepath.Join(root, "docs"), RootDir: root, Out: out}); err != nil {
		t.Fatalf("Build: %v", err)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	data, err := bookformat.ReadMetadata(context.Background(), "epub", f, info.Size())
	if err != nil {
		t.Fatalf("ReadMetadata: %v", err)
	}
	if data.Title != defaultTitle {
		t.Fatalf("название книги: %q", data.Title)
	}
	if data.Lang != "ru" {
		t.Fatalf("язык книги: %q", data.Lang)
	}
	if len(data.Authors) == 0 || data.Authors[0] != "EOPDS" {
		t.Fatalf("автор книги: %v", data.Authors)
	}
}

// TestBuildSmallBook: сборка на маленьком наборе документов — главы,
// внутренние ссылки и обложка-заглушка (нет картинок) не ломают сборку.
func TestBuildSmallBook(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "docs")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("docs/README.md", "# Содержание\n\n- [Первый](first.md)\n- [Второй](second.md)\n")
	write("docs/first.md", "# Первый\n\nТекст со ссылкой на [второй](second.md#часть) и на [сайт](https://example.org).\n")
	write("docs/second.md", "# Второй\n\n## Часть\n\nПодробности.\n")

	out := filepath.Join(t.TempDir(), "book.epub")
	if err := Build(Options{SrcDir: src, RootDir: root, Out: out}); err != nil {
		t.Fatalf("Build: %v", err)
	}
	zr, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	files := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(rc)
		rc.Close()
		files[f.Name] = string(data)
	}
	// Содержание первое (README_RUS.md в наборе нет).
	if !strings.Contains(files["OEBPS/ch-01.xhtml"], "Содержание") {
		t.Fatal("первой главой должно стать содержание")
	}
	first := files["OEBPS/ch-02.xhtml"]
	if !strings.Contains(first, `href="ch-03.xhtml#`) {
		t.Fatalf("ссылка на другой документ не переписана: %s", first)
	}
	if !strings.Contains(first, `href="https://example.org"`) {
		t.Fatal("внешняя ссылка изменена")
	}
	// Второй документ — подглава «Часть» попадает в оглавление.
	if !strings.Contains(files["OEBPS/nav.xhtml"], `ch-03.xhtml#sec-1`) {
		t.Fatalf("подглава не попала в nav.xhtml: %s", files["OEBPS/nav.xhtml"])
	}
	// Книга без картинок не должна ссылаться на несуществующие файлы.
	if strings.Contains(files["OEBPS/content.opf"], `media-type="image/`) {
		t.Fatal("в манифесте есть картинки, которых нет в наборе")
	}
	if !bytes.Contains([]byte(files["mimetype"]), []byte("application/epub+zip")) {
		t.Fatal("mimetype повреждён")
	}
}

// TestBuildRequiresPaths: без каталога документации или пути к книге
// сборка должна честно ругаться.
func TestBuildRequiresPaths(t *testing.T) {
	if err := Build(Options{Out: "x.epub"}); err == nil {
		t.Fatal("ожидалась ошибка без каталога документации")
	}
	if err := Build(Options{SrcDir: "docs"}); err == nil {
		t.Fatal("ожидалась ошибка без пути к книге")
	}
}
