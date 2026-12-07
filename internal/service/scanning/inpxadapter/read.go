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
	"sort"
	"strings"

	meta "github.com/iAHTOH/eopds/internal/media/metadata"
	"github.com/iAHTOH/eopds/internal/platform/logx"
	"github.com/iAHTOH/eopds/internal/service/scanning/dedup"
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
	// ImportRestricted — импортировать книги с DEL=1, у которых нет живой
	// копии (изъятые из публичного каталога). Такие записи помечаются как
	// ограниченные: карточка видна, скачивание - по праву пользователя.
	//
	// Точные копии (совпадают название, авторы и размер файла) не
	// импортируются никогда, даже при включённом флаге.
	ImportRestricted bool
}

// Result — итог чтения индексов.
type Result struct {
	Archives        int64
	BooksTotal      int64
	BooksDone       int64
	BooksDeleted    int64 // пропущено как удалённые в индексе (DEL=1)
	BooksRestricted int64 // импортировано как ограниченные (DEL=1 без копии)
	Errors          int64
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

	// Первый проход: собираем ключи живых книг, чтобы на втором понять,
	// есть ли у записи DEL=1 живая копия в этом же индексе.
	var live []string
	if opts.ImportRestricted {
		for {
			if ctx.Err() != nil {
				return nil
			}
			e, perr := r.Next()
			if perr != nil {
				if errors.Is(perr, io.EOF) {
					break
				}
				res.Errors++
				continue
			}
			res.BooksTotal++
			if !e.Deleted {
				live = append(live, dedup.Key(e.Title, e.Authors, e.Size))
			}
		}
		sort.Strings(live)
		r.Rewind()
	}

	res.Archives++
	// Второй проход (или единственный, если ограниченные не импортируем).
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
		if !opts.ImportRestricted {
			res.BooksTotal++
		}
		b := Adapt(e, relDir, relName, dataDir)

		// Удалённые книги (DEL=1). В индексе Flibusta их ~16% (114k из 713k).
		//
		// Почти все они - не дубли, а другие версии книг: по названию и
		// автору с чем-то живым совпадают ~90 тысяч записей, но по размеру
		// файла - лишь 157. Поэтому копию определяем по названию + авторам +
		// размеру, а всё остальное (изъятое из публичного каталога, обычно
		// по жалобам правообладателей) импортируем с пометкой "ограничено".
		if b.Deleted {
			if !opts.ImportRestricted {
				res.BooksDeleted++
				continue
			}
			k := dedup.Key(e.Title, e.Authors, e.Size)
			if hasKey(live, k) {
				res.BooksDeleted++
				continue
			}
			rec := b.Record()
			rec.Restricted = true
			opts.Emit(rec)
			res.BooksDone++
			res.BooksRestricted++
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

// hasKey проверяет наличие ключа в отсортированном срезе.
func hasKey(sorted []string, k string) bool {
	i := sort.SearchStrings(sorted, k)
	return i < len(sorted) && sorted[i] == k
}
