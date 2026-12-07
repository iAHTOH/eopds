// Package inpxadapter — чтение INPX-индексов библиотеки для сканера.
//
// В отличие от walk (обход ФС и ZIP), здесь индекс читается целиком из
// .inpx-архива: метаданные берутся из строк индекса, файлы книг не
// открываются. Это позволяет проиндексировать коллекцию за секунды вместо
// часов, но без аннотаций и реальных размеров файлов.
package inpxadapter

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	meta "github.com/iAHTOH/eopds/internal/media/metadata"
	"github.com/iAHTOH/eopds/internal/platform/logx"
	"github.com/iAHTOH/eopds/internal/service/scanning/inpx"
)

// Options — параметры чтения INPX.
type Options struct {
	Root   string // корень сканирования (контейнерный путь)
	Logger *logx.Logger
	// Emit вызывается для каждой записи (книга/ошибка).
	Emit func(meta.Record)
	// OnArchive вызывается после обработки каждого INPX-файла
	// (можно использовать для сохранения отпечатка архива).
	OnArchive func(archiveRel string, size, mtime int64)
}

// Result — итог чтения индексов.
type Result struct {
	Archives     int64
	BooksTotal   int64
	BooksDone    int64
	BooksDeleted int64 // пропущено как удалённые в индексе (DEL=1)
	Errors       int64
}

// Run находит все .inpx-файлы под Root и читает их по очереди.
// Для каждого INPX читаются только строки индекса; ZIP-архивы книг не
// открываются. Записи книг уходят в Emit с CatalogType=walk.CatINPX.
//
// Если ctx отменён, чтение прекращается, а Result отражает достигнутое.
func Run(ctx context.Context, opts Options) (Result, error) {
	var res Result
	if opts.Emit == nil || opts.Root == "" {
		return res, nil
	}
	log := opts.Logger
	if log == nil {
		log = logx.New(logx.LevelInfo)
	}

	var inpxFiles []string
	werr := filepath.WalkDir(opts.Root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			log.Warnf("inpx", "access %s: %v", path, err)
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if strings.EqualFold(filepath.Ext(d.Name()), ".inpx") {
			inpxFiles = append(inpxFiles, path)
		}
		return nil
	})
	if werr != nil {
		return res, werr
	}

	for _, abs := range inpxFiles {
		if ctx.Err() != nil {
			break
		}
		if err := readOne(ctx, abs, opts, log, &res); err != nil {
			log.Warnf("inpx", "read %s: %v", abs, err)
		}
	}
	return res, nil
}

// readOne читает один INPX-архив и отправляет записи книг.
func readOne(ctx context.Context, abs string, opts Options, log *logx.Logger, res *Result) error {
	relDir, relName := splitRel(opts.Root, abs)
	r, err := inpx.Open(abs)
	if err != nil {
		res.Errors++
		return err
	}
	defer r.Close()

	// Каталог с ZIP-архивами книг: обычно библиотека раскладывает архивы
	// в подкаталог по расширению (например, "fb2"). Если такого каталога нет,
	// архивы ищутся рядом с INPX.
	dataDir := detectDataDir(filepath.Dir(abs), relDir)

	res.Archives++
	for {
		if ctx.Err() != nil {
			return nil
		}
		e, perr := r.Next()
		if perr != nil {
			// Конец индекса: inpx.Next сообщает io.EOF.
			if errors.Is(perr, io.EOF) {
				break
			}
			res.Errors++
			continue
		}
		res.BooksTotal++
		b := Adapt(e, relDir, relName, dataDir)
		// Удалённые книги (DEL=1) пропускаем: в индексе Flibusta их ~16%
		// (114k из 713k), импортировать их — значит наполнять каталог
		// записями, которых нет в библиотеке.
		if b.Deleted {
			res.BooksDeleted++
			continue
		}
		if b.Filename == "" || b.Format == "" {
			res.Errors++
			continue
		}
		opts.Emit(b.Record())
		res.BooksDone++
	}

	if opts.OnArchive != nil {
		if fi, serr := os.Stat(abs); serr == nil {
			opts.OnArchive(joinRel(relDir, relName), fi.Size(), fi.ModTime().UnixNano())
		}
	}
	return nil
}

// detectDataDir определяет подкаталог с ZIP-архивами книг.
// Если в каталоге с INPX есть подкаталог, названный по расширению книги
// (fb2, pdf, ...), используется он; иначе пустая строка (архивы рядом).
func detectDataDir(absDir, relDir string) string {
	for _, ext := range []string{"fb2", "pdf", "djvu"} {
		fi, err := os.Stat(filepath.Join(absDir, ext))
		if err == nil && fi.IsDir() {
			return ext
		}
	}
	return ""
}

// splitRel разбивает абсолютный путь на (каталог относительно Root, имя файла).
func splitRel(root, abs string) (string, string) {
	name := filepath.Base(abs)
	dir := filepath.Dir(abs)
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." {
		return "", name
	}
	return strings.ReplaceAll(rel, "\\", "/"), name
}

// HasINPX сообщает, есть ли под root хотя бы один .inpx-файл.
// Удобно для решения «читать индекс или обходить ФС» перед запуском скана.
func HasINPX(root string) bool {
	found := false
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.EqualFold(filepath.Ext(d.Name()), ".inpx") {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}
