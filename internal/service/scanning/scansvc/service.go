// Package scansvc связывает готовый сканер (walk) с записью в новую БД.
//
// Сканер пишет поток JSON Lines в emit.Emitter. Здесь он подключается к
// io.Pipe: записи читаются построчно и импортируются через store.ImportBook
// в транзакциях (idempotent по (path, filename)).
package scansvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/iAHTOH/eopds/internal/events/emit"
	meta "github.com/iAHTOH/eopds/internal/media/metadata"
	"github.com/iAHTOH/eopds/internal/platform/logx"
	"github.com/iAHTOH/eopds/internal/service/scanning/inpxadapter"
	"github.com/iAHTOH/eopds/internal/service/scanning/walk"
	"github.com/iAHTOH/eopds/internal/store"
)

// Options — параметры запуска сканирования.
type Options struct {
	Roots   []string // каталоги сканирования
	Workers int
	Zip     bool
	Exts    []string
	Logger  *logx.Logger

	// OnProgress вызывается после обработки каждой книги (для UI-счётчика).
	OnProgress func(Progress)

	// OnError вызывается при ошибке чтения/разбора файла (relpath — путь
	// относительно корня, filename — имя внутри архива/файл, err — причина).
	OnError func(relpath, filename, errmsg string)

	// BatchSize — размер пачки книг для пакетной записи в БД (0 = 500).
	BatchSize int

	// FullRescan — игнорировать отпечатки и перечитать всё (принудит. скан).
	FullRescan bool

	// UseINPX — читать метаданные из INPX-индексов вместо обхода ZIP/FB2.
	// Если под Root не найдено .inpx, автоматически выполняется обычный обход
	// файловой системы (scan не завершается пустым результатом).
	UseINPX bool

	// ImportRestricted — при чтении INPX импортировать изъятые из публичного
	// каталога книги (DEL=1), у которых нет живой копии. Такие книги
	// помечаются как ограниченные. Действует только вместе с UseINPX.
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

// Result — итог сканирования.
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

// defaultBatchSize — размер пачки книг для пакетной записи в БД.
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

	pr, pw := io.Pipe()
	var wg sync.WaitGroup
	var importErr error
	var mu sync.Mutex

	// Таймеры фаз: показывают, куда реально уходит время (импорт в БД,
	// сохранение отпечатков, ожидание данных от сканера). Пишутся в лог
	// по накоплению, чтобы узкое место было видно без профилировщика.
	var tImport, tScanFiles, tWait atomic.Int64 // наносекунды
	lastReport := time.Now()
	reportPhases := func(force bool) {
		if opts.Logger == nil {
			return
		}
		mu.Lock()
		elapsed := time.Since(res.StartedAt) // время с начала скана
		mu.Unlock()
		if !force && time.Since(lastReport) < 20*time.Second {
			return
		}
		lastReport = time.Now()
		imp := time.Duration(tImport.Load())
		sf := time.Duration(tScanFiles.Load())
		wa := time.Duration(tWait.Load())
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

	// импортёр пишет накопленную пачку и обновляет статистику.
	// Возвращает false, если импорт прерван отменой ctx.
	flush := func(batch []store.IngestBook, fps map[string]store.FileFingerprint) bool {
		if len(batch) == 0 {
			return true
		}
		t0 := time.Now()
		br, err := st.ImportBooks(ctx, batch)
		d := time.Since(t0)
		tImport.Add(int64(d))
		// Подробность по пачке: сколько книг и мс на книгу. Видно, растёт ли
		// время по мере наполнения базы (индексы/дедлоки) или стабильно.
		if opts.Logger != nil && len(batch) > 0 {
			opts.Logger.Infof("scansvc", "пачка: %d книг за %s (%.2f мс/книга)",
				len(batch), d.Round(time.Millisecond),
				float64(d.Microseconds())/float64(len(batch))/1000)
		}

		// Сохранить отпечатки успешно импортированных файлов, чтобы следующий
		// скан их пропустил (вне блокировки UI-счётчиков).
		if err == nil && len(fps) > 0 {
			t1 := time.Now()
			if serr := st.SaveScanFiles(ctx, fps); serr != nil && opts.Logger != nil {
				opts.Logger.Warnf("scansvc", "save scan files: %v", serr)
			}
			tScanFiles.Add(int64(time.Since(t1)))
		}

		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			// Отмена контекста — штатная остановка, не ошибка импорта.
			if ctx.Err() != nil {
				return false
			}
			// Сбой самой транзакции: считаем ошибками всю пачку.
			res.ImportErrors += int64(len(batch))
			if opts.Logger != nil {
				opts.Logger.Warnf("scansvc", "import batch failed (%d books): %v", len(batch), err)
			}
			return true
		}
		res.BooksParsed += br.Created + br.Updated
		res.BooksCreated += br.Created
		res.BooksUpdated += br.Updated
		res.ImportErrors += br.Errors
		return true
	}

	emitProgress := func() {
		if opts.OnProgress == nil {
			return
		}
		mu.Lock()
		p := Progress{
			Found:   res.BooksFound,
			Parsed:  res.BooksParsed,
			Created: res.BooksCreated,
			Updated: res.BooksUpdated,
			Errors:  res.ImportErrors,
			Skipped: res.Skipped,
		}
		mu.Unlock()
		opts.OnProgress(p)
	}

	loggedErrs := 0

	// Читатель: построчно разбирает JSON, копит книги в пачку и сбрасывает.
	wg.Add(1)
	go func() {
		defer wg.Done()
		r := bufio.NewReaderSize(pr, 256*1024)
		batch := make([]store.IngestBook, 0, batchSize)
		fps := make(map[string]store.FileFingerprint, batchSize)
		for {
			tw := time.Now()
			line, err := r.ReadBytes('\n')
			// Ожидание данных от сканера (чтение pipe) — отдельная фаза:
			// если она доминирует, тормозит разбор/чтение индекса, а не БД.
			tWait.Add(int64(time.Since(tw)))
			if len(line) > 0 {
				var rec meta.Record
				if jerr := json.Unmarshal(bytes.TrimRight(line, "\r\n"), &rec); jerr == nil {
					switch rec.Kind {
					case meta.KindBook:
						mu.Lock()
						res.BooksFound++
						mu.Unlock()
						batch = append(batch, ingestFromRecord(rec))
						// Отпечаток отдельного файла (архивы учтём на KindArchiveEnd).
						if rec.CatalogType != 1 && rec.MTime != 0 {
							if key := fileFingerprintKey(rec); key != "" {
								fps[key] = store.FileFingerprint{Size: rec.Size, MTime: rec.MTime}
							}
						}
						if len(batch) >= batchSize {
							if !flush(batch, fps) {
								_ = pr.Close()
								return
							}
							batch = batch[:0]
							fps = make(map[string]store.FileFingerprint, batchSize)
							emitProgress()
							reportPhases(false)
						}
					case meta.KindArchiveEnd:
						// Отпечаток архива: если size+mtime не изменятся,
						// следующий скан пропустит весь zip целиком.
						if rec.ArchivePath != "" && rec.MTime != 0 {
							fps[rec.ArchivePath] = store.FileFingerprint{Size: rec.Size, MTime: rec.MTime}
						}
					case meta.KindError:
						mu.Lock()
						res.ImportErrors++
						n := loggedErrs
						loggedErrs++
						mu.Unlock()
						if opts.Logger != nil && n < maxLoggedImportErrors {
							opts.Logger.Warnf("scansvc", "parse error %s/%s: %s", rec.RelPath, rec.Filename, rec.Error)
						}
						if opts.OnError != nil {
							opts.OnError(rec.RelPath, rec.Filename, rec.Error)
						}
					case meta.KindStats:
						// Итоговая статистика walk — только для логов; наши
						// счётчики импорта уже точны. Берём лишь число
						// пропущенных (неизменившихся) файлов для отчёта.
						mu.Lock()
						res.Skipped = rec.Skipped
						mu.Unlock()
					}
				}
			}
			if err != nil {
				break
			}
		}
		// Остаток пачки.
		flush(batch, fps)
		emitProgress()
		reportPhases(true)
		_ = pr.Close()
	}()

	// Отпечатки уже прочитанных файлов для инкрементального скана.
	var known map[string]meta.Fingerprint
	if !opts.FullRescan {
		if sf, err := st.ScanFiles(ctx); err == nil {
			known = make(map[string]meta.Fingerprint, len(sf))
			for k, v := range sf {
				known[k] = meta.Fingerprint{Size: v.Size, MTime: v.MTime}
			}
		} else if opts.Logger != nil {
			opts.Logger.Warnf("scansvc", "load scan files (full rescan): %v", err)
		}
	}

	// Писатель: сканер шлёт записи в pipe.
	for _, root := range opts.Roots {
		if ctx.Err() != nil {
			break
		}
		em := emit.New(pw)
		func() {
			defer func() { _ = em.Flush() }()
			defer func() {
				// не даём панике воркеров уронить процесс
				if rec := recover(); rec != nil {
					mu.Lock()
					importErr = fmt.Errorf("scansvc: panic in scan: %v", rec)
					mu.Unlock()
				}
			}()
			var inpxRes inpxadapter.Result
			if opts.UseINPX {
				// Режим «INPX, если он есть»: индексы ищутся под корнем.
				inpxRes, _ = inpxadapter.Run(ctx, inpxadapter.Options{
					Root:             root,
					Logger:           opts.Logger,
					ImportRestricted: opts.ImportRestricted,
					Emit: func(rec meta.Record) {
						em.Write(rec)
					},
					OnArchive: func(archiveRel string, size, mtime int64) {
						em.Write(meta.Record{
							Kind:        meta.KindArchiveEnd,
							ArchivePath: archiveRel,
							Size:        size,
							MTime:       mtime,
						})
					},
				})
				// Индекс нашёлся и дал книги — файловый обход не нужен.
				// Иначе (INPX нет/они пусты) не бросаем скан: честно
				// обходим файлы как обычно, чтобы коллекция не осталась пустой.
				if inpxRes.BooksDone > 0 {
					return
				}
				if opts.Logger != nil {
					opts.Logger.Warnf("scansvc",
						"INPX включён, но индекс не найден или пуст в %s — выполняю обычный обход файлов", root)
				}
			}
			walk.Run(walk.Options{
				Ctx:        ctx,
				Root:       root,
				Workers:    opts.Workers,
				Zip:        opts.Zip,
				Exts:       opts.Exts,
				Logger:     opts.Logger,
				Emitter:    em,
				Known:      known,
				FullRescan: opts.FullRescan,
			})
		}()
	}
	_ = pw.Close()
	wg.Wait()

	// Убрать каталоги, пропавшие с диска (без книг и без детей).
	// Только если скан не был прерван — иначе prune удалит «ещё не дойденные».
	if ctx.Err() == nil {
		if _, err := st.PruneCatalogs(ctx); err != nil {
			opts.Logger.Warnf("scansvc", "prune catalogs: %v", err)
		}
	}

	res.Elapsed = time.Since(res.StartedAt)
	// Отмена пользователем — не ошибка, но и не успешное завершение:
	// вызывающая сторона должна знать, что скан прерван.
	res.Cancelled = ctx.Err() != nil
	if importErr != nil {
		return res, importErr
	}
	return res, nil
}

// ingestFromRecord превращает запись сканера в IngestBook для store.
func ingestFromRecord(rec meta.Record) store.IngestBook {
	var seriesTitle string
	var seriesIndex int
	if rec.Series != nil {
		seriesTitle = rec.Series.Title
		seriesIndex = rec.Series.Index
	}
	return store.IngestBook{
		CatalogType: rec.CatalogType,
		RelPath:     rec.RelPath,
		BookPath:    rec.BookPath,
		Filename:    rec.Filename,
		Format:      rec.Format,
		Size:        rec.Size,
		Title:       rec.Title,
		Lang:        rec.Lang,
		DocDate:     rec.DocDate,
		Annotation:  rec.Annotation,
		Authors:     rec.Authors,
		Genres:      rec.Genres,
		SeriesTitle: seriesTitle,
		SeriesIndex: seriesIndex,
		LibRate:     rec.LibRate,
		// Книги, изъятые из публичного каталога (DEL=1 в INPX без живой
		// копии): карточка видна, скачивание - по праву пользователя.
		Restricted: rec.Restricted,
	}
}

// fileFingerprintKey возвращает ключ отпечатка отдельного файла-книги:
// RelPath + "/" + Filename (полный путь относительно корня скана).
// Пустая строка — если ключ не определить.
func fileFingerprintKey(rec meta.Record) string {
	if rec.RelPath == "" || rec.RelPath == "." {
		return rec.Filename
	}
	if rec.Filename == "" {
		return rec.RelPath
	}
	return rec.RelPath + "/" + rec.Filename
}
