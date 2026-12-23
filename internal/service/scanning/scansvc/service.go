// Package scansvc связывает сканер с пакетным импортом метаданных в БД.
package scansvc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/iAHTOH/eopds/internal/events/emit"
	"github.com/iAHTOH/eopds/internal/media/bookformat"
	meta "github.com/iAHTOH/eopds/internal/media/metadata"
	"github.com/iAHTOH/eopds/internal/platform/logx"
	"github.com/iAHTOH/eopds/internal/service/scanning/inpxadapter"
	"github.com/iAHTOH/eopds/internal/service/scanning/walk"
	"github.com/iAHTOH/eopds/internal/store"
)

type Options struct {
	Roots   []string // каталоги сканирования
	Workers int
	Zip     bool
	Exts    []string
	Logger  *logx.Logger

	// OnProgress вызывается после пачки и при завершении (для UI-счётчика).
	OnProgress func(Progress)

	// OnError сообщает об ошибках чтения, разбора и записи в БД.
	OnError func(relpath, filename, errmsg string)
	// OnEmptyFile сообщает о пропущенном пустом файле книги.
	OnEmptyFile func(path string)

	// BatchSize — размер пачки книг для пакетной записи в БД (0 = 500).
	BatchSize int

	// FullRescan — игнорировать отпечатки и перечитать всё (принудит. скан).
	FullRescan bool

	// UseINPX читает индексы. Если .inpx в корне не найдены, сканер обходит файлы.
	UseINPX bool

	// ImportRestricted сохраняет записи DEL=1 без живой копии как ограниченные. Требует UseINPX.
	ImportRestricted bool
}

// Progress — снимок прогресса сканирования (для отображения в UI).
type Progress struct {
	Found    int64
	Parsed   int64
	Created  int64
	Updated  int64
	Errors   int64
	Archives int64
	Skipped  int64 // пропущено как неизменившиеся
}

type Result struct {
	Roots        []string
	BooksFound   int64
	BooksParsed  int64
	BooksCreated int64
	BooksUpdated int64
	ImportErrors int64
	Skipped      int64         // файлов/архивов пропущено как неизменившиеся
	StartedAt    time.Time     // когда началось сканирование
	Elapsed      time.Duration // общая длительность
	Cancelled    bool          // скан прерван пользователем (кнопка «Остановить»)
}

// maxLoggedImportErrors — сколько первых ошибок импорта писать в лог.
const maxLoggedImportErrors = 20

const defaultBatchSize = 500

// Run сканирует каталоги roots и пишет результат в БД.
//
// Книги из потока сканера накапливаются в буфер и пишутся пачками
// (store.ImportBooks — одна транзакция на пачку). Это убирает thousands
// BEGIN/COMMIT при первичном сканировании и повторные SELECT справочников
// (авторы/серии/жанры/каталоги кэшируются в пределах пачки).
//
// Отмена ctx останавливает цикл без «ложных» ошибок импорта: недописанная
// пачка сбрасывается, а прерванная — не учитывается в Errors.
func Run(ctx context.Context, st store.Store, opts Options) (Result, error) {
	res := Result{Roots: opts.Roots, StartedAt: time.Now()}
	if len(opts.Exts) == 0 {
		opts.Exts = bookformat.Extensions()
	}
	if len(opts.Roots) == 0 {
		return res, nil
	}

	// Кэши импорта (каталоги/справочники) действительны только в пределах
	// одного скана: между сканами базу могли очистить или пересоздать, и
	// закэшированные id станут недействительными. Сбрасываем в начале —
	// это покрывает и случай внешейшего изменения БД (psql, другой инстанс).
	st.ResetIngestCaches()
	// Предзагрузка справочников: один SELECT на таблицу вместо десятков
	// тысяч SELECT-ов на каждую первую встречу автора/жанра (авторов ~15k).
	// Ошибка не критична: импорт пойдёт через обычный SELECT ... ON CONFLICT.
	if opts.Logger != nil {
		t0 := time.Now()
		if err := st.PreloadIngestCaches(ctx); err != nil {
			opts.Logger.Warnf("scansvc", "предзагрузка справочников: %v", err)
		} else {
			opts.Logger.Infof("scansvc", "справочники предзагружены за %s", time.Since(t0).Round(time.Millisecond))
		}
	}

	batchSize := opts.BatchSize
	if batchSize <= 0 {
		batchSize = defaultBatchSize
	}

	records := make(chan meta.Record, 64)
	var wg sync.WaitGroup

	// Таймеры фаз: показывают, куда реально уходит время (импорт в БД,
	// сохранение отпечатков, ожидание данных от сканера). Пишутся в лог
	// по накоплению, чтобы узкое место было видно без профилировщика.
	var tImport, tScanFiles, tWait time.Duration
	lastReport := time.Now()
	reportPhases := func(force bool) {
		if opts.Logger == nil {
			return
		}
		elapsed := time.Since(res.StartedAt) // время с начала скана
		if !force && time.Since(lastReport) < 20*time.Second {
			return
		}
		lastReport = time.Now()
		imp, sf, wa := tImport, tScanFiles, tWait
		busy := imp + sf + wa
		pct := func(d time.Duration) float64 {
			if busy <= 0 {
				return 0
			}
			return float64(d) * 100 / float64(busy)
		}
		opts.Logger.Infof("scansvc",
			"фазы за %s: импорт %s (%.0f%%), отпечатки %s (%.0f%%), ожидание сканера %s (%.0f%%)",
			elapsed.Round(time.Second),
			imp.Round(time.Millisecond), pct(imp),
			sf.Round(time.Millisecond), pct(sf),
			wa.Round(time.Millisecond), pct(wa))
	}

	// The importer is the only writer of results, fingerprints and reports.
	type archiveCheckpoint struct {
		fp   store.FileFingerprint
		keys []string
	}
	archives := make(map[string]archiveCheckpoint)
	failedArchives := make(map[string]bool)
	startedArchives := make(map[string][]string)
	failedFiles := make(map[string]bool)
	loggedErrors := 0
	reportError := func(path, name, reason string, count int64) {
		res.ImportErrors += count
		if opts.Logger != nil && loggedErrors < maxLoggedImportErrors {
			opts.Logger.Warnf("scansvc", "%s %s: %s", path, name, reason)
			loggedErrors++
		}
		if opts.OnError != nil {
			opts.OnError(path, name, reason)
		}
	}
	type pendingBook struct {
		record meta.Record
		book   store.IngestBook
	}
	saveFingerprints := func(fps map[string]store.FileFingerprint) {
		if ctx.Err() != nil || len(fps) == 0 {
			return
		}
		t0 := time.Now()
		if err := st.SaveScanFiles(ctx, fps); err != nil && ctx.Err() == nil {
			reportError("", "", fmt.Sprintf("save scan fingerprints: %v", err), 1)
		}
		tScanFiles += time.Since(t0)
	}
	flush := func(batch []pendingBook) bool {
		if len(batch) == 0 {
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		books := make([]store.IngestBook, len(batch))
		for i, item := range batch {
			books[i] = item.book
		}
		t0 := time.Now()
		br, err := st.ImportBooks(ctx, books)
		d := time.Since(t0)
		tImport += d
		if err != nil && ctx.Err() != nil {
			return false
		}
		if opts.Logger != nil {
			opts.Logger.Infof("scansvc", "пачка: %d книг за %s (%.2f мс/книга)",
				len(batch), d.Round(time.Millisecond), float64(d.Microseconds())/float64(len(batch))/1000)
		}

		failed := make(map[int]error, len(br.Failures))
		for _, failure := range br.Failures {
			failed[failure.Index] = failure.Err
		}
		// If a store cannot identify failed records, do not checkpoint the batch.
		unidentified := br.Errors != int64(len(failed))
		if err != nil {
			reportError(batch[0].book.BookPath, batch[0].book.Filename,
				fmt.Sprintf("import batch (%d records): %v", len(batch), err), int64(len(batch)))
		} else if unidentified {
			reportError(batch[0].book.BookPath, batch[0].book.Filename, "import batch: unidentified failed records", br.Errors)
		}
		fps := make(map[string]store.FileFingerprint)
		for i, item := range batch {
			rec := item.record
			failure, knownFailure := failed[i]
			if knownFailure && err == nil && !unidentified {
				reportError(item.book.BookPath, item.book.Filename, fmt.Sprintf("import book: %v", failure), 1)
			}
			if err != nil || unidentified || knownFailure {
				if rec.CatalogType == walk.CatZip {
					failedArchives[rec.BookPath] = true
				} else if rec.CatalogType == walk.CatNormal {
					failedFiles[sourceFile(rec.BookPath, rec.Filename)] = true
				}
				continue
			}
			if rec.CatalogType == walk.CatNormal && rec.MTime != 0 {
				key := fileFingerprintKey(sourceFile(rec.BookPath, rec.Filename))
				fps[key] = store.FileFingerprint{Size: rec.Size, MTime: rec.MTime}
			}
		}
		saveFingerprints(fps)
		if err == nil {
			res.BooksFound += br.RestrictionsUpdated
			res.BooksParsed += br.Created + br.Updated
			res.BooksCreated += br.Created
			res.BooksUpdated += br.Updated
		}
		return ctx.Err() == nil
	}

	emitProgress := func() {
		if opts.OnProgress == nil {
			return
		}
		p := Progress{
			Found:   res.BooksFound,
			Parsed:  res.BooksParsed,
			Created: res.BooksCreated,
			Updated: res.BooksUpdated,
			Errors:  res.ImportErrors,
			Skipped: res.Skipped,
		}
		opts.OnProgress(p)
	}

	// Читатель накапливает и импортирует книги, затем сохраняет отпечатки архивов.
	wg.Add(1)
	go func() {
		defer wg.Done()
		batch := make([]pendingBook, 0, batchSize)
		completed := make(map[string]store.FileFingerprint)
		for {
			tw := time.Now()
			rec, ok := <-records
			tWait += time.Since(tw)
			if !ok {
				break
			}
			switch rec.Kind {
			case meta.KindBook:
				if !rec.RestrictExistingOnly {
					res.BooksFound++
				}
				batch = append(batch, pendingBook{rec, ingestFromRecord(rec)})
				if len(batch) >= batchSize {
					flush(batch)
					batch = batch[:0]
					emitProgress()
					reportPhases(false)
				}
			case meta.KindArchiveStart:
				startedArchives[rec.ArchivePath] = rec.CheckpointKeys
			case meta.KindArchiveEnd:
				if rec.ArchivePath != "" && rec.MTime != 0 {
					archives[rec.ArchivePath] = archiveCheckpoint{fp: store.FileFingerprint{Size: rec.Size, MTime: rec.MTime}, keys: rec.CheckpointKeys}
				}
			case meta.KindError:
				if rec.ArchivePath != "" {
					failedArchives[rec.ArchivePath] = true
					if rec.RelPath == "" {
						rec.RelPath = rec.ArchivePath
					}
				} else if rec.Filename != "" {
					failedFiles[sourceFile(rec.RelPath, rec.Filename)] = true
				}
				reportError(rec.RelPath, rec.Filename, rec.Error, 1)
			case meta.KindEmptyFile:
				path := sourceFile(rec.RelPath, rec.Filename)
				if opts.OnEmptyFile != nil {
					opts.OnEmptyFile(path)
				}
				if rec.ArchivePath == "" && rec.MTime != 0 {
					completed[fileFingerprintKey(path)] = store.FileFingerprint{Size: rec.Size, MTime: rec.MTime}
				}
			case meta.KindStats:
				res.Skipped += rec.Skipped
			}
		}
		if flush(batch) && ctx.Err() == nil {
			// A ZIP checkpoint is safe only when the producer, parsers and
			// importer have all finished processing its entries.
			for path, archive := range archives {
				if !failedArchives[path] {
					for _, key := range archive.keys {
						completed[key] = archive.fp
					}
				}
			}
			saveFingerprints(completed)
		}
		toForget := make([]string, 0, len(failedFiles)+len(failedArchives))
		for path := range failedFiles {
			toForget = append(toForget, fileFingerprintKey(path))
		}
		for path, keys := range startedArchives {
			if _, completed := archives[path]; !completed || failedArchives[path] || ctx.Err() != nil {
				toForget = append(toForget, keys...)
			}
		}
		if len(toForget) > 0 {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			err := st.ForgetScanFiles(cleanupCtx, toForget)
			cancel()
			if err != nil {
				reportError("", "", err.Error(), 1)
			}
		}
		emitProgress()
		reportPhases(true)
	}()

	// Отпечатки уже прочитанных файлов для инкрементального скана.
	var known map[string]meta.Fingerprint
	if !opts.FullRescan {
		if sf, err := st.ScanFiles(ctx); err == nil {
			known = make(map[string]meta.Fingerprint, len(sf))
			for k, v := range sf {
				known[k] = meta.Fingerprint{Size: v.Size, MTime: v.MTime}
			}
		} else if ctx.Err() == nil {
			records <- meta.Record{Kind: meta.KindError, Error: fmt.Sprintf("load scan fingerprints: %v", err)}
		}
	}

	// Each root is converted to the store's path namespace before import.
	for _, root := range opts.Roots {
		if ctx.Err() != nil {
			break
		}
		scope := func(path string) string { return sourcePath(st.LibraryRoot(), root, path) }
		// walk and the INPX adapter emit paths relative to their own root.
		write := func(rec meta.Record) {
			if rec.BookPath != "" || rec.Kind == meta.KindBook {
				rec.BookPath = scope(rec.BookPath)
			}
			if rec.RelPath != "" {
				rec.RelPath = scope(rec.RelPath)
			}
			if rec.ArchivePath != "" {
				rec.ArchivePath = scope(rec.ArchivePath)
			}
			select {
			case records <- rec:
			case <-ctx.Done():
			}
		}
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			if err == nil {
				err = fmt.Errorf("not a directory")
			}
			write(meta.Record{Kind: meta.KindError, RelPath: root, Error: err.Error()})
			continue
		}
		var indexed inpxadapter.Result
		if opts.UseINPX {
			inpxResult, err := inpxadapter.Run(ctx, inpxadapter.Options{
				Root: root, Logger: opts.Logger, ImportRestricted: opts.ImportRestricted,
				Emit: write,
				OnError: func(path string, err error) {
					write(meta.Record{Kind: meta.KindError, RelPath: path, Error: err.Error()})
				},
				OnExcluded: func(rec meta.Record) {
					rec.RestrictExistingOnly = true
					write(rec)
				},
			})
			indexed = inpxResult
			if err != nil {
				write(meta.Record{Kind: meta.KindError, RelPath: root, Error: err.Error()})
				indexed.Errors++
			}
			if indexed.Errors != 0 && len(indexed.IndexedDirs) == 0 {
				indexed.IndexedDirs = []string{""}
				indexed.FailedIndexDirs = []string{""}
			}
		}
		walk.Run(walk.Options{
			Ctx: ctx, Root: root, Workers: opts.Workers, Zip: opts.Zip, Exts: opts.Exts,
			Logger: opts.Logger, Emitter: emit.NewRecords(write),
			Known: known, FullRescan: opts.FullRescan,
			FingerprintKey: func(path string) string { return fileFingerprintKey(scope(path)) },
			ExtraArchiveKey: func(path string, exts []string) string {
				return "//extra-v1/" + strings.Join(exts, ",") + "/" + scope(path)
			},
			IndexedFormats:    indexed.IndexedFormats,
			SkipFB2:           func(path string) bool { return inIndexedDirectory(path, indexed.IndexedDirs) },
			SkipArchiveExtras: func(path string) bool { return inIndexedDirectory(path, indexed.FailedIndexDirs) },
		})
	}
	close(records)
	wg.Wait()

	// Убрать каталоги, пропавшие с диска (без книг и без детей).
	// Только если скан не был прерван — иначе prune удалит «ещё не дойденные».
	if ctx.Err() == nil && res.ImportErrors == 0 {
		if _, err := st.PruneCatalogs(ctx); err != nil {
			reportError("", "", fmt.Sprintf("prune catalogs: %v", err), 1)
			emitProgress()
		}
	}

	st.InvalidateLibraryCache()
	res.Elapsed = time.Since(res.StartedAt)
	// Отмена пользователем — не ошибка, но и не успешное завершение:
	// вызывающая сторона должна знать, что скан прерван.
	res.Cancelled = ctx.Err() != nil
	return res, nil
}

func ingestFromRecord(rec meta.Record) store.IngestBook {
	var seriesTitle string
	var seriesIndex int
	if rec.Series != nil {
		seriesTitle = rec.Series.Title
		seriesIndex = rec.Series.Index
	}
	isINPX := rec.CatalogType == walk.CatINPX
	parsedFB2 := rec.Format == "fb2"
	missing := rec.Missing
	if !isINPX {
		missing |= meta.MissingLibraryRating
	}
	return store.IngestBook{
		Missing:               missing,
		CatalogType:           rec.CatalogType,
		RelPath:               rec.RelPath,
		BookPath:              rec.BookPath,
		Filename:              rec.Filename,
		LegacyFilename:        rec.LegacyFilename,
		ContentKey:            rec.ContentKey,
		RestrictionKnown:      isINPX && missing&meta.MissingRestriction == 0,
		RestrictExistingOnly:  rec.RestrictExistingOnly,
		Format:                rec.Format,
		Size:                  rec.Size,
		Title:                 rec.Title,
		Lang:                  rec.Lang,
		DocDate:               rec.DocDate,
		Annotation:            rec.Annotation,
		AnnotationUnavailable: isINPX || (!parsedFB2 && strings.TrimSpace(rec.Annotation) == ""),
		Authors:               rec.Authors,
		Genres:                rec.Genres,
		SeriesTitle:           seriesTitle,
		SeriesIndex:           seriesIndex,
		LibRate:               rec.LibRate,
		// Книги, изъятые из публичного каталога (DEL=1 в INPX без живой
		// копии): карточка видна, скачивание - по праву пользователя.
		Restricted: rec.Restricted,
	}
}

func sourceFile(dir, name string) string {
	if dir == "" || dir == "." {
		return name
	}
	return dir + "/" + name
}

// A versioned key forces a one-time rescan of files checkpointed by older builds.
func fingerprintKey(path string) string { return "//v2/" + path }

func fileFingerprintKey(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".fb2", ".zip":
		return fingerprintKey(path)
	default:
		return "//format-v1/" + path
	}
}

func inIndexedDirectory(path string, dirs []string) bool {
	path = filepath.ToSlash(path)
	for _, dir := range dirs {
		if dir == "" || dir == "." || strings.HasPrefix(path, dir+"/") {
			return true
		}
	}
	return false
}

// sourcePath keeps legacy relative paths under the library base. Books outside
// it use the explicit double-slash namespace understood by the file store.
func sourcePath(base, root, local string) string {
	p := filepath.FromSlash(local)
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	p, _ = filepath.Abs(p)
	if rel, err := filepath.Rel(base, p); err == nil && filepath.IsLocal(rel) {
		return filepath.ToSlash(rel)
	}
	return "//" + filepath.ToSlash(p)
}
