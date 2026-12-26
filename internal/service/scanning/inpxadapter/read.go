// Package inpxadapter — чтение INPX-индексов библиотеки для сканера.
//
// В отличие от walk (обход ФС и ZIP), здесь индекс читается целиком из
// .inpx-архива: метаданные берутся из строк индекса, файлы книг не
// открываются. Это позволяет проиндексировать коллекцию за секунды вместо
// часов, но без аннотаций и реальных размеров файлов.
package inpxadapter

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	meta "github.com/iAHTOH/eopds/internal/media/metadata"
	"github.com/iAHTOH/eopds/internal/platform/logx"
	"github.com/iAHTOH/eopds/internal/service/scanning/dedup"
	"github.com/iAHTOH/eopds/internal/service/scanning/inpx"
)

type Options struct {
	Root   string // корень сканирования (контейнерный путь)
	Logger *logx.Logger
	// Emit вызывается для каждой записи (книга/ошибка).
	Emit       func(meta.Record)
	OnError    func(path string, err error)
	OnExcluded func(meta.Record)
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

type Result struct {
	IndexedDirs     []string
	FailedIndexDirs []string
	IndexedFormats  map[string]map[string]bool
	IndexesFound    int
	Archives        int64
	BooksTotal      int64
	BooksDone       int64
	BooksDeleted    int64 // пропущено как удалённые в индексе (DEL=1)
	BooksRestricted int64 // импортировано как ограниченные (DEL=1 без копии)
	Errors          int64
}

// Run находит все .inpx-файлы под Root и читает их по очереди.
// Метаданные берутся из индекса. Центральный каталог ZIP позволяет
// сопоставить вложенные записи без чтения содержимого книг.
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

	report := func(path string, err error) {
		res.Errors++
		log.Warnf("inpx", "%s: %v", path, err)
		if opts.OnError != nil {
			opts.OnError(path, err)
		}
	}
	var inpxFiles []string
	werr := filepath.WalkDir(opts.Root, func(path string, d os.DirEntry, err error) error {
		if ctx.Err() != nil {
			return filepath.SkipAll
		}
		if err != nil {
			report(path, err)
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

	res.IndexesFound = len(inpxFiles)
	res.IndexedFormats = make(map[string]map[string]bool)
	for _, abs := range inpxFiles {
		dir, _ := splitRel(opts.Root, abs)
		res.IndexedDirs = append(res.IndexedDirs, dir)
	}
	for _, abs := range inpxFiles {
		if ctx.Err() != nil {
			break
		}
		errorsBefore := res.Errors
		if err := readOne(ctx, abs, opts, &res, report); err != nil {
			report(abs, err)
		}
		if res.Errors != errorsBefore {
			dir, _ := splitRel(opts.Root, abs)
			res.FailedIndexDirs = append(res.FailedIndexDirs, dir)
		}
	}
	return res, nil
}

func readOne(ctx context.Context, abs string, opts Options, res *Result, report func(string, error)) error {
	relDir, relName := splitRel(opts.Root, abs)
	r, err := inpx.Open(abs)
	if err != nil {
		return err
	}
	defer r.Close()

	// Каталог с ZIP-архивами книг: обычно библиотека раскладывает архивы
	// в подкаталог по расширению (например, "fb2"). Если такого каталога нет,
	// архивы ищутся рядом с INPX.
	dataDir := detectDataDir(filepath.Dir(abs), relDir)
	entries := archiveEntries{root: opts.Root}
	resolve := func(b Book) (meta.Record, bool) {
		rec := b.Record()
		if err := entries.resolve(&rec); err != nil {
			report(abs, err)
			return meta.Record{}, false
		}
		return rec, true
	}

	// The first pass collects live copies, or applies exclusions before
	// the import pass so a live row can restore the status of the same key.
	var live []string
	var liveFiles map[string]struct{}
	if opts.ImportRestricted {
		liveFiles = make(map[string]struct{})
	}
	if opts.ImportRestricted || opts.OnExcluded != nil {
		for {
			if ctx.Err() != nil {
				return nil
			}
			e, perr := r.NextContext(ctx)
			if perr != nil {
				if errors.Is(perr, io.EOF) {
					break
				}
				if ctx.Err() != nil {
					return nil
				}
				continue // reported in the import pass
			}
			if e.Deleted == opts.ImportRestricted {
				continue
			}
			b := Adapt(e, relDir, relName, dataDir)
			if !validBook(b) {
				continue
			}
			if opts.ImportRestricted {
				live = append(live, dedup.Key(e.Title, e.Authors, e.Size))
				r := b.Record()
				if entries.resolve(&r) == nil {
					liveFiles[r.BookPath+"\x00"+r.Filename] = struct{}{}
				}
			} else {
				rec := b.Record()
				if entries.resolve(&rec) == nil {
					rec.Restricted = true
					opts.OnExcluded(rec)
				}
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
		e, perr := r.NextContext(ctx)
		if perr != nil {
			// Конец индекса: inpx.Next сообщает io.EOF.
			if errors.Is(perr, io.EOF) {
				break
			}
			if ctx.Err() != nil {
				return nil
			}
			report(abs, perr)
			continue
		}
		res.BooksTotal++
		b := Adapt(e, relDir, relName, dataDir)

		if !validBook(b) {
			report(abs, fmt.Errorf("invalid book entry in %s: %q, format %q", e.Archive, b.Filename, b.Format))
			continue
		}

		// Include excluded rows: the INPX remains authoritative for this
		// format in its archive during the supplemental file walk.
		indexed := b.Record()
		archive := filepath.ToSlash(filepath.Clean(indexed.BookPath))
		if res.IndexedFormats[archive] == nil {
			res.IndexedFormats[archive] = make(map[string]bool)
		}
		res.IndexedFormats[archive][strings.ToLower(indexed.Format)] = true
		rec, ok := resolve(b)
		if !ok {
			continue
		}
		if b.Deleted {
			rec.Restricted = true
			if _, sameFile := liveFiles[rec.BookPath+"\x00"+rec.Filename]; !opts.ImportRestricted || sameFile {
				res.BooksDeleted++
				continue
			}
			if hasKey(live, dedup.Key(e.Title, e.Authors, e.Size)) {
				res.BooksDeleted++
				if opts.OnExcluded != nil {
					opts.OnExcluded(rec)
				}
				continue
			}
			res.BooksRestricted++
		}
		opts.Emit(rec)
		res.BooksDone++
	}

	if opts.OnArchive != nil {
		if fi, serr := os.Stat(abs); serr == nil {
			opts.OnArchive(joinRel(relDir, relName), fi.Size(), fi.ModTime().UnixNano())
		}
	}
	return nil
}

// Keep only the current archive's central directory. INP rows for the
// same archive are consecutive, and regular FB2 data is never opened here.
type archiveEntries struct {
	root    string
	archive string
	exact   map[string]bool
	byBase  map[string]string
}

func (a *archiveEntries) resolve(rec *meta.Record) error {
	if a.archive != rec.BookPath {
		a.archive, a.exact, a.byBase = rec.BookPath, nil, nil
		zr, err := zip.OpenReader(filepath.Join(a.root, filepath.FromSlash(a.archive)))
		if err == nil {
			a.exact = make(map[string]bool, len(zr.File))
			a.byBase = make(map[string]string, len(zr.File))
			for _, entry := range zr.File {
				if entry.FileInfo().IsDir() {
					continue
				}
				a.exact[entry.Name] = true
				base := strings.ToLower(path.Base(entry.Name))
				if _, exists := a.byBase[base]; exists {
					a.byBase[base] = "" // ambiguous basename
				} else {
					a.byBase[base] = entry.Name
				}
			}
			_ = zr.Close()
		}
	}
	base := path.Base(rec.Filename)
	match, exists := a.byBase[strings.ToLower(base)]
	if !a.exact[rec.Filename] && rec.Filename == base && exists {
		if match == "" {
			return fmt.Errorf("%s: ambiguous ZIP entry %q", rec.BookPath, rec.Filename)
		}
		rec.Filename = match
	}
	if match != "" && match == rec.Filename && path.Base(match) != match {
		rec.LegacyFilename = path.Base(match)
	}
	return nil
}

func validBook(b Book) bool {
	return b.Filename != "" && b.Format != "" && filepath.IsLocal(b.Filename) &&
		!strings.Contains(b.Filename, "\\")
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
