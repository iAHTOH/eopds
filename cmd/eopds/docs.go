// Команда docs-epub собирает документацию репозитория в один EPUB.
// Нужна для демостенда: читалка не открывает markdown, поэтому
// «Документация» в каталоге демо — это одна книга с главами.
package main

import (
	"errors"
	"flag"
	"fmt"

	"github.com/iAHTOH/eopds/internal/media/docsgen"
)

// runDocsEPUB — сборка книги: eopds docs-epub --src docs --root . --out guide.epub.
func runDocsEPUB(args []string) error {
	var (
		src   string
		root  string
		out   string
		title string
		lang  string
	)
	fs := flag.NewFlagSet("docs-epub", flag.ContinueOnError)
	fs.StringVar(&src, "src", "docs", "каталог документации")
	fs.StringVar(&root, "root", "", "корень репозитория (README_RUS.md, SECURITY.md, картинки); по умолчанию родитель каталога документации")
	fs.StringVar(&out, "out", "", "путь к создаваемому файлу EPUB")
	fs.StringVar(&title, "title", "", "название книги (по умолчанию «Руководство EOPDS»)")
	fs.StringVar(&lang, "lang", "", "язык книги (по умолчанию ru)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if out == "" {
		return errors.New("docs-epub: укажите --out (путь к файлу EPUB)")
	}
	if err := docsgen.Build(docsgen.Options{
		SrcDir: src, RootDir: root, Out: out, Title: title, Lang: lang,
	}); err != nil {
		return err
	}
	fmt.Println(out)
	return nil
}
