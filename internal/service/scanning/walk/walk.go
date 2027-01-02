// Package walk параллельно читает книги из файловой системы и ZIP-архивов.
// Обход отправляет файлы и архивы в jobs. Воркеры распаковывают записи ZIP в entries.
// Отдельный пул разбирает XML, чтобы записи одного архива обрабатывались параллельно.
package walk

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/iAHTOH/eopds/internal/events/emit"
	"github.com/iAHTOH/eopds/internal/media/bookformat"
	"github.com/iAHTOH/eopds/internal/media/contentkey"
	"github.com/iAHTOH/eopds/internal/media/fb2"
	meta "github.com/iAHTOH/eopds/internal/media/metadata"
	"github.com/iAHTOH/eopds/internal/platform/logx"
)

// CatalogType — числовые типы каталогов, синхронизированы с opdsdb.CAT_*.
const (
	CatNormal = 0
	CatZip    = 1
	CatINPX   = 2
)

type Options struct {
	Root    string   // EOPDS_ROOT_LIB
	Workers int      // число воркеров (горутин-обработчиков)
	Zip     bool     // сканировать ли ZIP-архивы
	Exts    []string // расширения книг (в нижнем регистре, с точкой): ".fb2", ...
	Debug   bool     // подробные логи
	Logger  *logx.Logger
	Emitter *emit.Emitter

	// Known — отпечатки ранее прочитанных файлов/архивов (path -> size+mtime).
	// Если nil — инкрементальность выключена (полный скан).
	Known          map[string]meta.Fingerprint
	FingerprintKey func(string) string
	// Separate checkpoints for extra formats allow inspecting old ZIP directories
	// without decompressing their already indexed FB2 entries.
	ExtraArchiveKey   func(string, []string) string
	SkipFB2           func(string) bool
	SkipArchiveExtras func(string) bool
	IndexedFormats    map[string]map[string]bool
	// FullRescan — игнорировать Known и перечитать всё (например, принудительно).
	FullRescan bool

	// Ctx — контекст отмены (кнопка «Остановить»). nil — без отмены.
	// При отмене обход прекращается, воркеры дообрабатывают текущие задачи
	// и завершаются; итоговая статистика содержит достигнутое.
	Ctx context.Context
}

// ctxOf возвращает контекст опций или фоновый (если не задан).
func ctxOf(opts Options) context.Context {
	if opts.Ctx == nil {
		return context.Background()
	}
	return opts.Ctx
}

type job struct {
	kind           int    // jobFile | jobZip
	absPath        string // абсолютный путь к файлу/архиву
	relDir         string // путь относительно Root (для БД)
	name           string // имя файла (для БД)
	format         string // расширение без точки
	size           int64
	relPath        string // полный путь относительно Root (для отпечатка)
	mtime          int64  // unix-время модификации (наносекунды)
	extensions     map[string]struct{}
	checkpointKeys []string
}

const (
	jobFile = iota
	jobZip
)

// Stats — счётчики сканирования (атомарные).
type Stats struct {
	booksFound   int64
	booksParsed  int64
	archivesSeen int64
	badBooks     int64
	badArchives  int64
	skipped      int64 // пропущено как неизменившиеся

	// Замеры времени в наносекундах (atomic): открытие ZIP, разбор записей
	// ZIP, разбор отдельных файлов, передача записей в поток.
	zipOpenNS   int64
	zipParseNS  int64
	fileParseNS int64
	emitNS      int64

	// Отдельные замеры внутри zip_parse: чтение+распаковка записи (память)
	// и разбор XML. Нужны, чтобы понять, упирается ли скан в диск или в CPU.
	zipReadNS  int64
	xmlParseNS int64
}

func addNS(cnt *int64, d time.Duration) {
	atomic.AddInt64(cnt, int64(d))
}

func ms(ns int64) float64 { return float64(ns) / float64(time.Millisecond) }

// numCPU возвращает число доступных ядер с учётом лимита контейнера.
//
// runtime.NumCPU в контейнере видит ВСЕ ядра хоста, даже если контейнеру
// выделена часть. Тогда автоподбор воркеров создал бы лишние горутины и
// конкуренцию за CPU-квоту. Поэтому берём минимум из числа ядер и
// cgroup-лимита; при отсутствии лимита работает NumCPU.
func numCPU() int {
	n := runtime.NumCPU()
	if n < 1 {
		n = 1
	}
	// cgroup v2.
	if lim := readCgroupInt("/sys/fs/cgroup/cpu.max", true); lim > 0 && lim < int64(n) {
		n = int(lim)
	}
	// cgroup v1.
	if lim := readCgroupInt("/sys/fs/cgroup/cpu/cpu.cfs_quota_us", false); lim > 0 {
		period := readCgroupInt("/sys/fs/cgroup/cpu/cpu.cfs_period_us", false)
		if period <= 0 {
			period = 100000
		}
		if q := lim / period; q > 0 && q < int64(n) {
			n = int(q)
		}
	}
	if n < 1 {
		n = 1
	}
	return n
}

// readCgroupInt читает первое целое из файла cgroup.
// cgroup v2 для CPU пишет "max 100000" — при divide берём первое поле.
func readCgroupInt(path string, takeFirst bool) int64 {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(b))
	if len(fields) == 0 {
		return 0
	}
	field := strings.TrimSpace(string(b))
	if takeFirst || len(fields) > 1 {
		field = fields[0]
	}
	if field == "max" {
		return 0
	}
	v, err := strconv.ParseInt(field, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

// normalizeWorkers приводит запрошенное число воркеров к корректному.
//
// 0 и отрицательные значения означают автоподбор по числу ядер: именно
// такого контракта ждёт scansvc.Options (там передаётся Workers: 0).
// Раньше 0 превращалось в 1, и веб-сканер работал в один поток.
func normalizeWorkers(n int) int {
	if n > 0 {
		return n
	}
	return numCPU()
}

// Run выполняет сканирование. Возвращает итоговую статистику.
//
// Статистика также отправляется в поток как Record{Kind: KindStats}.
func Run(opts Options) {
	// 0 означает автоподбор по числу ядер, а не один воркер: веб-сканер
	// передаёт именно 0. См. normalizeWorkers.
	opts.Workers = normalizeWorkers(opts.Workers)
	log := opts.Logger
	if log == nil {
		// Защита от вызова без логгера (тесты/встраивание): walk.Run не должен
		// падать из-за nil, скан важнее сообщений.
		log = logx.New(logx.LevelInfo)
	}
	em := opts.Emitter

	log.Infof("walk", "starting scan: root=%s workers=%d zip=%v exts=%v", opts.Root, opts.Workers, opts.Zip, opts.Exts)

	var stats Stats
	if len(opts.Exts) == 0 {
		opts.Exts = bookformat.Extensions()
	}
	extSet := make(map[string]struct{}, len(opts.Exts))
	for _, e := range opts.Exts {
		extSet[strings.ToLower(e)] = struct{}{}
	}

	jobs := make(chan job, opts.Workers*4)

	// entries — распакованные книги, ожидающие разбора XML.
	// Размер канала ограничен, а объём буферов дополнительно учитывается
	// глобальным бюджетом памяти zipReadBudget (до разбора и после него).
	entries := make(chan zipEntry, opts.Workers)

	var wgRead, wgParse sync.WaitGroup

	start := time.Now()

	// Пул разборщиков: берёт распакованные книги и разбирает XML.
	// Их число равно числу воркеров: каждая книга занимает одно ядро
	// на 0.2 мс, так что больше и не нужно.
	for i := 0; i < opts.Workers; i++ {
		wgParse.Add(1)
		go func() {
			defer wgParse.Done()
			for e := range entries {
				parseZipEntry(e, opts, em, log, &stats)
			}
		}()
	}

	// Воркеры чтения: читают задачи, распаковывают записи архивов в память
	// и отправляют их разборщикам.
	for i := 0; i < opts.Workers; i++ {
		wgRead.Add(1)
		go func(id int) {
			defer wgRead.Done()
			for j := range jobs {
				if ctxOf(opts).Err() != nil {
					continue // отмена: дорабатываем очередь вхолостую
				}
				processJob(j, opts, em, log, &stats, entries)
			}
		}(i)
	}

	// Производитель: обход дерева.
	produce(opts, jobs, em, log, &stats, extSet)

	close(jobs)
	wgRead.Wait()
	// Разборщики завершатся, когда закроется канал entries: его закрываем
	// только после того, как все воркеры чтения закончили отправку.
	close(entries)
	wgParse.Wait()

	elapsed := time.Since(start)

	// Итоговая статистика — в поток данных (для Python-адаптера)
	// и краткая сводка в лог.
	em.Write(meta.Record{
		Kind:         meta.KindStats,
		BooksFound:   atomic.LoadInt64(&stats.booksFound),
		BooksParsed:  atomic.LoadInt64(&stats.booksParsed),
		ArchivesSeen: atomic.LoadInt64(&stats.archivesSeen),
		BadBooks:     atomic.LoadInt64(&stats.badBooks),
		BadArchives:  atomic.LoadInt64(&stats.badArchives),
		ElapsedMS:    float64(elapsed.Milliseconds()),
		Workers:      opts.Workers,
		Skipped:      atomic.LoadInt64(&stats.skipped),
		ZipOpenMS:    ms(atomic.LoadInt64(&stats.zipOpenNS)),
		ZipParseMS:   ms(atomic.LoadInt64(&stats.zipParseNS)),
		ZipReadMS:    ms(atomic.LoadInt64(&stats.zipReadNS)),
		XMLParseMS:   ms(atomic.LoadInt64(&stats.xmlParseNS)),
		FileParseMS:  ms(atomic.LoadInt64(&stats.fileParseNS)),
		EmitMS:       ms(atomic.LoadInt64(&stats.emitNS)),
	})
	log.Infof("walk", "scan done: found=%d parsed=%d skipped=%d archives=%d bad=%d/%d elapsed=%s",
		atomic.LoadInt64(&stats.booksFound),
		atomic.LoadInt64(&stats.booksParsed),
		atomic.LoadInt64(&stats.skipped),
		atomic.LoadInt64(&stats.archivesSeen),
		atomic.LoadInt64(&stats.badBooks),
		atomic.LoadInt64(&stats.badArchives),
		elapsed,
	)
	// Разбивка времени — уровнем debug: при обычной работе она не нужна,
	// но должна быть под рукой без правки кода (EOPDS_LOG_LEVEL=debug).
	// Суммы по воркерам могут превышать elapsed — это нормально.
	log.Debugf("walk", "scan timing (сумма по воркерам): zip_open=%.1fms zip_parse=%.1fms zip_read=%.1fms xml_parse=%.1fms file_parse=%.1fms emit=%.1fms elapsed=%dms",
		ms(atomic.LoadInt64(&stats.zipOpenNS)),
		ms(atomic.LoadInt64(&stats.zipParseNS)),
		ms(atomic.LoadInt64(&stats.zipReadNS)),
		ms(atomic.LoadInt64(&stats.xmlParseNS)),
		ms(atomic.LoadInt64(&stats.fileParseNS)),
		ms(atomic.LoadInt64(&stats.emitNS)),
		elapsed.Milliseconds(),
	)
}

func produce(opts Options, jobs chan<- job, em *emit.Emitter, log *logx.Logger, stats *Stats, extSet map[string]struct{}) {
	root := opts.Root
	ctx := ctxOf(opts)
	walkErr := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		// Отмена: прекращаем обход (текущие задачи дообработают воркеры).
		if ctx.Err() != nil {
			return filepath.SkipAll
		}
		if err != nil {
			log.Warnf("walk", "error accessing %s: %v", path, err)
			em.Write(meta.Record{Kind: meta.KindError, RelPath: path, Error: err.Error()})
			return nil // не прерываем весь обход из-за одного элемента
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		ext := strings.ToLower(filepath.Ext(name))
		relDir, rerr := filepath.Rel(root, filepath.Dir(path))
		if rerr != nil {
			relDir = "."
		}

		if ext == ".zip" {
			if !opts.Zip {
				return nil
			}
			info, ierr := d.Info()
			if ierr != nil {
				log.Warnf("walk", "stat error %s: %v", path, ierr)
				em.Write(meta.Record{Kind: meta.KindError, RelPath: path, Error: ierr.Error()})
				return nil
			}
			relPath := normalizeRel(relDir, name)
			selected, checkpoints := archivePlan(opts, extSet, relPath, info)
			if len(selected) == 0 {
				atomic.AddInt64(&stats.skipped, 1)
				return nil
			}
			select {
			case jobs <- job{
				kind:       jobZip,
				absPath:    path,
				relDir:     relDir,
				name:       name,
				size:       info.Size(),
				relPath:    relPath,
				mtime:      info.ModTime().UnixNano(),
				extensions: selected, checkpointKeys: checkpoints,
			}:
			case <-ctx.Done():
				return filepath.SkipAll
			}
			return nil
		}

		if _, ok := extSet[ext]; !ok {
			return nil
		}
		if ext == ".fb2" && opts.SkipFB2 != nil && opts.SkipFB2(normalizeRel(relDir, name)) {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			log.Warnf("walk", "stat error %s: %v", path, ierr)
			em.Write(meta.Record{Kind: meta.KindError, RelPath: path, Error: ierr.Error()})
			return nil
		}
		relPath := normalizeRel(relDir, name)
		if unchanged(opts, relPath, info) {
			atomic.AddInt64(&stats.skipped, 1)
			return nil
		}
		select {
		case jobs <- job{
			kind:    jobFile,
			absPath: path,
			relDir:  relDir,
			name:    name,
			format:  strings.TrimPrefix(ext, "."),
			size:    info.Size(),
			relPath: relPath,
			mtime:   info.ModTime().UnixNano(),
		}:
		case <-ctx.Done():
			return filepath.SkipAll
		}
		return nil
	})
	if walkErr != nil {
		log.Errorf("walk", "tree walk failed: %v", walkErr)
		em.Write(meta.Record{Kind: meta.KindError, RelPath: root, Error: walkErr.Error()})
	}
}

// zipEntry — распакованная запись архива, готовая к разбору.
//
// Между чтением и разбором передаётся именно []byte, а не *zip.File:
// разбирать *zip.File в другом воркере нельзя, потому что позиция чтения
// в архиве общая, и два одновременных чтения из одного 15-гигабайтного
// файла давали столько же, сколько одно (замерено).
type zipEntry struct {
	// key — ключ содержимого записи (по заголовку ZIP, без распаковки).
	key            string
	archiveRel     string // путь к архиву относительно Root (идёт в БД)
	legacyFilename string
	name           string // имя файла внутри архива
	format         string // расширение без точки
	size           int64  // распакованный размер
	data           []byte // содержимое книги
	budgetTokens   int64  // токены zipReadBudget, удерживаемые до конца разбора
}

func processJob(j job, opts Options, em *emit.Emitter, log *logx.Logger, stats *Stats, entries chan<- zipEntry) {
	switch j.kind {
	case jobFile:
		emitFileBook(j, opts, em, log, stats, CatNormal, j.relDir, j.name, j.absPath, j.size)
	case jobZip:
		atomic.AddInt64(&stats.archivesSeen, 1)
		processZip(j, opts, em, log, stats, j.extensions, entries)
	}
}

func emitFileBook(j job, opts Options, em *emit.Emitter, log *logx.Logger, stats *Stats, catalogType int, relPath, name, absPath string, size int64) {
	atomic.AddInt64(&stats.booksFound, 1)
	if size == 0 {
		log.Warnf("walk", "skipping empty file %s (0 bytes)", absPath)
		em.Write(meta.Record{Kind: meta.KindEmptyFile, RelPath: relPath, Filename: name, MTime: j.mtime})
		return
	}

	format := strings.ToLower(filepath.Ext(name))
	format = strings.TrimPrefix(format, ".")

	parseStart := time.Now()
	data, key, err := parseBookFile(ctxOf(opts), absPath, format, size, log)
	addNS(&stats.fileParseNS, time.Since(parseStart))
	if ctxOf(opts).Err() != nil {
		return
	}
	if err != nil {
		atomic.AddInt64(&stats.badBooks, 1)
		log.Warnf("walk", "parse error %s: %v", absPath, err)
		em.Write(meta.Record{
			Kind:     meta.KindError,
			RelPath:  relPath,
			Filename: name,
			Error:    err.Error(),
		})
		return
	}

	atomic.AddInt64(&stats.booksParsed, 1)

	missing := metadataMissing(format, name, &data)
	rec := meta.Record{
		Kind:        meta.KindBook,
		CatalogType: catalogType,
		RelPath:     relPath,
		Filename:    name,
		Format:      format,
		Size:        size,
		ContentKey:  key,
		MTime:       j.mtime,
		Title:       data.Title,
		Missing:     missing,
		Lang:        data.Lang,
		DocDate:     data.DocDate,
		Annotation:  data.Annotation,
		Authors:     data.Authors,
		Genres:      data.Genres,
		Series:      data.Series,
		BookPath:    relPath,
	}
	emitStart := time.Now()
	em.Write(rec)
	addNS(&stats.emitNS, time.Since(emitStart))
	log.Debugf("walk", "book parsed: %s/%s (%s)", relPath, name, format)
}

// processZip открывает архив и отправляет его записи на разбор.
//
// Обычные FB2 распаковываем в память и передаём пулу разборщиков.
// У крупных книг читаем метаданные прямо из потока, пока архив открыт.
func processZip(j job, opts Options, em *emit.Emitter, log *logx.Logger, stats *Stats, extSet map[string]struct{}, entries chan<- zipEntry) {
	// rel_path для книг внутри ZIP — путь к каталогу с архивом.
	archiveRel := filepath.Join(j.relDir, j.name)

	em.Write(meta.Record{Kind: meta.KindArchiveStart, ArchivePath: archiveRel, CheckpointKeys: j.checkpointKeys})
	log.Debugf("walk", "archive start: %s", archiveRel)

	// Замер открытия архива: чтение центрального каталога. На больших ZIP
	// это заметная доля времени и не зависит от числа воркеров.
	openStart := time.Now()
	zr, err := zip.OpenReader(j.absPath)
	addNS(&stats.zipOpenNS, time.Since(openStart))
	if err != nil {
		atomic.AddInt64(&stats.badArchives, 1)
		log.Warnf("walk", "cannot open zip %s: %v", j.absPath, err)
		em.Write(meta.Record{Kind: meta.KindError, ArchivePath: archiveRel, Error: err.Error()})
		return
	}
	defer zr.Close()

	// Разбор записей архива: распаковка + XML. Меряем суммарно, отдельно
	// от открытия: эти фазы ускоряются параллелизмом, а открытие — нет.
	parseStart := time.Now()
	defer func() { addNS(&stats.zipParseNS, time.Since(parseStart)) }()

	ctx := ctxOf(opts)
	basenames := make(map[string]int, len(zr.File))
	for _, f := range zr.File {
		if !f.FileInfo().IsDir() {
			basenames[strings.ToLower(filepath.Base(f.Name))]++
		}
	}
	for _, f := range zr.File {
		if ctx.Err() != nil {
			return
		}
		if f.FileInfo().IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(f.Name))
		if _, ok := extSet[ext]; !ok {
			continue
		}
		format := strings.TrimPrefix(ext, ".")

		atomic.AddInt64(&stats.booksFound, 1)
		var legacyFilename string
		base := filepath.Base(f.Name)
		if base != f.Name && basenames[strings.ToLower(base)] == 1 {
			legacyFilename = base
		}
		if f.UncompressedSize64 > math.MaxInt64 {
			atomic.AddInt64(&stats.badBooks, 1)
			em.Write(meta.Record{Kind: meta.KindError, RelPath: archiveRel, ArchivePath: archiveRel, Filename: f.Name, Error: "invalid ZIP entry size"})
			continue
		}
		if f.UncompressedSize64 == 0 {
			log.Warnf("walk", "skipping empty file %s/%s (0 bytes)", archiveRel, f.Name)
			em.Write(meta.Record{Kind: meta.KindEmptyFile, RelPath: archiveRel, ArchivePath: archiveRel, Filename: f.Name})
			continue
		}
		if format != "fb2" || f.UncompressedSize64 > maxZipEntry {
			parseStreamedZipEntry(ctx, f, archiveRel, legacyFilename, format, em, log, stats)
			continue
		}

		// Распаковка в память ДО разбора, крупными блоками.
		//
		// Почему не «просто передать rc в парсер»: encoding/xml читает
		// поток порциями по 4 КБ, а flate за ним читает сжатые данные
		// через bufio.Reader такого же размера. Каждая порция уходит в
		// zip-декомпрессор как отдельный pread64 по произвольному смещению
		// внутри архива (архивы в библиотеке до 15 ГБ, page cache их не
		// удерживает). На HDD случайное чтение по 4 КБ — 16 мс против
		// 0.026 мс последовательного, и потому полный скан тратил на
		// разбор 96% времени: ~330 мс на книгу.
		//
		// readZipEntry читает запись целиком в память; разбирает её уже
		// другой пул, без I/O.
		readStart := time.Now()
		data, tokens, rerr := readZipEntry(ctx, f)
		addNS(&stats.zipReadNS, time.Since(readStart))
		if rerr != nil {
			atomic.AddInt64(&stats.badBooks, 1)
			log.Warnf("walk", "cannot read %s in %s: %v", f.Name, j.absPath, rerr)
			em.Write(meta.Record{
				Kind:        meta.KindError,
				RelPath:     archiveRel,
				ArchivePath: archiveRel,
				Filename:    f.Name,
				Error:       rerr.Error(),
			})
			continue
		}
		if len(data) == 0 {
			zipReadBudget.release(tokens)
			log.Warnf("walk", "skipping empty file %s/%s (0 bytes)", archiveRel, f.Name)
			em.Write(meta.Record{Kind: meta.KindEmptyFile, RelPath: archiveRel, ArchivePath: archiveRel, Filename: f.Name})
			continue
		}

		select {
		case entries <- zipEntry{
			key:            contentkey.KeyZipEntry(f),
			archiveRel:     archiveRel,
			name:           f.Name,
			legacyFilename: legacyFilename,
			format:         format,
			size:           int64(f.UncompressedSize64),
			data:           data,
			budgetTokens:   tokens,
		}:
		case <-ctx.Done():
			zipReadBudget.release(tokens)
			return
		}
	}

	em.Write(meta.Record{Kind: meta.KindArchiveEnd, ArchivePath: archiveRel, Size: j.size, MTime: j.mtime, CheckpointKeys: j.checkpointKeys})
}

// parseZipEntry разбирает распакованную книгу и отправляет Record.
//
// Работает параллельно на пуле разборщиков. Основное время здесь —
// разбор XML (0.2 мс на книгу по замеру), поэтому очередь entries
// почти всегда пуста.
func parseZipEntry(e zipEntry, opts Options, em *emit.Emitter, log *logx.Logger, stats *Stats) {
	if e.budgetTokens > 0 {
		defer zipReadBudget.release(e.budgetTokens)
	}
	xmlStart := time.Now()
	parsed, perr := parseBookBytes(e.data, e.format)
	addNS(&stats.xmlParseNS, time.Since(xmlStart))
	if perr != nil {
		atomic.AddInt64(&stats.badBooks, 1)
		log.Warnf("walk", "parse error %s in %s: %v", e.name, e.archiveRel, perr)
		em.Write(meta.Record{
			Kind:        meta.KindError,
			RelPath:     e.archiveRel,
			ArchivePath: e.archiveRel,
			Filename:    e.name,
			Error:       perr.Error(),
		})
		return
	}

	emitArchiveBook(e, parsed, em, stats)
}

func parseStreamedZipEntry(ctx context.Context, f *zip.File, archive, legacy, format string, em *emit.Emitter, log *logx.Logger, stats *Stats) {
	var data meta.BookData
	reader, err := f.Open()
	if err == nil {
		if format == "fb2" {
			start := time.Now()
			data, err = readLargeFB2Metadata(ctx, reader)
			addNS(&stats.zipReadNS, time.Since(start))
		} else {
			data = readOtherMetadata(ctx, reader, int64(f.UncompressedSize64), format, archive+"/"+f.Name, log)
		}
		if closeErr := reader.Close(); err == nil && closeErr != nil {
			err = fmt.Errorf("закрытие записи ZIP: %w", closeErr)
		}
	}
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		atomic.AddInt64(&stats.badBooks, 1)
		log.Warnf("walk", "cannot read %s in %s: %v", f.Name, archive, err)
		em.Write(meta.Record{Kind: meta.KindError, RelPath: archive, ArchivePath: archive, Filename: f.Name, Error: err.Error()})
		return
	}
	emitArchiveBook(zipEntry{key: contentkey.KeyZipEntry(f), archiveRel: archive, legacyFilename: legacy, name: f.Name, format: format, size: int64(f.UncompressedSize64)}, data, em, stats)
}

const maxFB2Header = 2 << 20

// Парсер допускает частичный XML. Запоминаем ошибку источника отдельно,
// чтобы при сбое распаковки не сохранить отпечаток всего архива.
type fb2HeaderReader struct {
	ctx context.Context
	src io.LimitedReader
	err error
}

func (r *fb2HeaderReader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	if err := r.ctx.Err(); err != nil {
		r.err = err
		return 0, err
	}
	if r.src.N == 0 {
		r.err = fmt.Errorf("заголовок FB2 превышает предел %d байт", maxFB2Header)
		return 0, r.err
	}
	n, err := r.src.Read(p)
	r.err = err
	return n, err
}

// fb2.Parse останавливается на </description>. Ограничиваем и случай, когда
// этого тега нет: тело книги и вложения могут занимать сотни мегабайт.
func readLargeFB2Metadata(ctx context.Context, r io.Reader) (meta.BookData, error) {
	tokens := zipReadBudget.tokensFor(maxFB2Header)
	if err := zipReadBudget.acquireTokens(ctx, tokens); err != nil {
		return meta.BookData{}, fmt.Errorf("резерв памяти для заголовка FB2: %w", err)
	}
	defer zipReadBudget.release(tokens)

	header := &fb2HeaderReader{ctx: ctx, src: io.LimitedReader{R: r, N: maxFB2Header}}
	data, err := fb2.Parse(header)
	if header.err != nil {
		return meta.BookData{}, fmt.Errorf("чтение заголовка FB2: %w", header.err)
	}
	if err != nil {
		return meta.BookData{}, fmt.Errorf("разбор заголовка FB2: %w", err)
	}
	return data, nil
}

func emitArchiveBook(e zipEntry, data meta.BookData, em *emit.Emitter, stats *Stats) {
	atomic.AddInt64(&stats.booksParsed, 1)
	missing := metadataMissing(e.format, e.name, &data)
	start := time.Now()
	em.Write(meta.Record{
		Kind: meta.KindBook, CatalogType: CatZip, RelPath: e.archiveRel,
		Filename: e.name, LegacyFilename: e.legacyFilename, Format: e.format,
		Size: e.size, ContentKey: e.key, BookPath: e.archiveRel, Title: data.Title, Lang: data.Lang,
		DocDate: data.DocDate, Annotation: data.Annotation, Authors: data.Authors,
		Genres: data.Genres, Series: data.Series, Missing: missing,
	})
	addNS(&stats.emitNS, time.Since(start))
}

// normalizeRel строит путь файла относительно корня: relDir/name без "./".
func normalizeRel(relDir, name string) string {
	if relDir == "." || relDir == "" {
		return name
	}
	return relDir + "/" + name
}

// unchanged сообщает, что файл уже читался и не изменился (size+mtime совпали).
// При FullRescan или при отсутствии Known всегда возвращает false.
func unchanged(opts Options, relPath string, info os.FileInfo) bool {
	if opts.FullRescan || opts.Known == nil {
		return false
	}
	if opts.FingerprintKey != nil {
		relPath = opts.FingerprintKey(relPath)
	}
	return unchangedKey(opts, relPath, info)
}

// parseBookFile читает метаданные книги и считает ключ её содержимого.
// Ключ берётся с того же открытого файла: два коротких чтения по краям,
// без повторного открытия.
func parseBookFile(ctx context.Context, absPath, format string, size int64, log *logx.Logger) (meta.BookData, string, error) {
	f, err := os.Open(absPath)
	if err != nil {
		return meta.BookData{}, "", err
	}
	defer f.Close()
	key, kerr := contentkey.KeyFile(f, size)
	if kerr != nil {
		// Ключ не критичен для импорта: книгу всё равно добавляем.
		log.Debugf("walk", "content key unavailable for %s: %v", absPath, kerr)
		key = ""
	}
	if key != "" {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return meta.BookData{}, "", err
		}
	}
	if format == "fb2" {
		data, err := fb2.Parse(f)
		return data, key, err
	}
	return readOtherMetadata(ctx, f, size, format, absPath, log), key, ctx.Err()
}

func readOtherMetadata(ctx context.Context, r io.Reader, size int64, format, source string, log *logx.Logger) meta.BookData {
	data, err := bookformat.ReadMetadata(ctx, format, r, size)
	if err != nil && ctx.Err() == nil {
		log.Debugf("walk", "metadata unavailable for %s: %v", source, err)
	}
	return data
}

func metadataMissing(format, name string, data *meta.BookData) meta.MissingFields {
	if format == "fb2" {
		return 0
	}
	var missing meta.MissingFields
	if strings.TrimSpace(data.Title) == "" {
		base := filepath.Base(name)
		data.Title = strings.TrimSuffix(base, filepath.Ext(base))
		missing |= meta.MissingTitle
	}
	if data.Lang == "" {
		missing |= meta.MissingLanguage
	}
	if data.DocDate == "" {
		missing |= meta.MissingDocDate
	}
	if len(data.Authors) == 0 {
		missing |= meta.MissingAuthors
	}
	if len(data.Genres) == 0 {
		missing |= meta.MissingGenres
	}
	if data.Series == nil {
		missing |= meta.MissingSeries
	}
	return missing
}

func archivePlan(opts Options, exts map[string]struct{}, relPath string, info os.FileInfo) (map[string]struct{}, []string) {
	selected := make(map[string]struct{})
	var checkpoints []string
	baseKey := relPath
	if opts.FingerprintKey != nil {
		baseKey = opts.FingerprintKey(relPath)
	}
	// Keep compatibility with callers supplying only the legacy checkpoint.
	if opts.ExtraArchiveKey == nil {
		if !unchanged(opts, relPath, info) {
			return exts, []string{baseKey}
		}
		return selected, nil
	}
	if _, ok := exts[".fb2"]; ok && !opts.IndexedFormats[relPath]["fb2"] && (opts.SkipFB2 == nil || !opts.SkipFB2(relPath)) && !unchangedKey(opts, baseKey, info) {
		selected[".fb2"] = struct{}{}
		checkpoints = append(checkpoints, baseKey)
	}
	if opts.SkipArchiveExtras != nil && opts.SkipArchiveExtras(relPath) {
		return selected, checkpoints
	}
	var extras []string
	for ext := range exts {
		if ext != ".fb2" && ext != ".fb2.zip" && ext != ".zip" && !opts.IndexedFormats[relPath][strings.TrimPrefix(ext, ".")] {
			extras = append(extras, ext)
		}
	}
	if len(extras) > 0 {
		slices.Sort(extras)
		key := opts.ExtraArchiveKey(relPath, extras)
		if !unchangedKey(opts, key, info) {
			for _, ext := range extras {
				selected[ext] = struct{}{}
			}
			checkpoints = append(checkpoints, key)
		}
	}
	return selected, checkpoints
}

func unchangedKey(opts Options, key string, info os.FileInfo) bool {
	if opts.FullRescan || opts.Known == nil {
		return false
	}
	fp, ok := opts.Known[key]
	return ok && fp.Size == info.Size() && fp.MTime == info.ModTime().UnixNano()
}

// readZipEntry раскатывает содержимое записи архива в память.
//
// Разбор идёт сразу из []byte: декодер XML больше не тянет данные из
// zip-декомпрессора порциями по 4 КБ, а тот в свою очередь не делает
// pread64 на каждую порцию. На HDD случайное чтение в 360 раз медленнее
// последовательного (0.3 МБ/с против 110 МБ/с), поэтому разница
// на большой библиотеке принципиальная.
//
// Размер блока подобран как компромисс: слишком мелкий блок снова даёт
// много вызовов, слишком крупный — лишнюю память (файлы в архивах до
// десятков мегабайт). 256 КБ — это 18 вызовов на типичную книгу 4.6 МБ
// против сотен при чтении по 4 КБ.
func readZipEntry(ctx context.Context, f *zip.File) (data []byte, tokens int64, err error) {
	if f.UncompressedSize64 > maxZipEntry {
		return nil, 0, fmt.Errorf("размер записи %d байт превышает предел %d", f.UncompressedSize64, maxZipEntry)
	}
	// Резервируем весь заявленный размер записи атомарно ДО открытия файла:
	// рост буфера с удержанием уже занятых токенов приводил к взаимной
	// блокировке нескольких воркеров при исчерпании общего бюджета.
	reserved := zipReadBudget.tokensFor(int64(f.UncompressedSize64))
	if aerr := zipReadBudget.acquireTokens(ctx, reserved); aerr != nil {
		return nil, 0, aerr
	}
	held := reserved
	defer func() {
		if err != nil {
			zipReadBudget.release(held)
			tokens = 0
			data = nil
		}
	}()

	rc, err := f.Open()
	if err != nil {
		return nil, 0, err
	}
	defer rc.Close()

	size := int64(f.UncompressedSize64)
	buf := make([]byte, int(size))
	read := 0
	for read < len(buf) {
		if cerr := ctx.Err(); cerr != nil {
			err = cerr
			return nil, 0, err
		}
		n, rerr := rc.Read(buf[read:])
		read += n
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			err = rerr
			return nil, 0, err
		}
	}
	if int64(read) != size {
		err = fmt.Errorf("размер записи %d байт не совпадает с заявленным в заголовке %d", read, size)
		return nil, 0, err
	}
	// Заголовок мог занижать размер: лишний байт в потоке — ошибка, а не
	// повод перевыделять буфер под удержанными токенами.
	var probe [1]byte
	n, perr := rc.Read(probe[:])
	if n > 0 {
		err = fmt.Errorf("размер записи превышает заявленный в заголовке %d байт", size)
		return nil, 0, err
	}
	if perr != nil && !errors.Is(perr, io.EOF) {
		err = perr
		return nil, 0, err
	}
	return buf, held, nil
}

func parseBookBytes(data []byte, format string) (meta.BookData, error) {
	if format == "fb2" {
		return fb2.Parse(bytes.NewReader(data))
	}
	return bookformat.ReadMetadata(context.Background(), format, bytes.NewReader(data), int64(len(data)))
}

// maxZipEntry ограничивает размер записи, распаковываемой в память целиком.
const maxZipEntry = 64 << 20

// zipMemoryBudget ограничивает суммарный объём одновременно удерживаемых
// распакованных записей (в чтении, очереди и пуле разборщиков).
const (
	zipMemoryBudget = 128 << 20
	zipBudgetUnit   = 64 << 10
)

var zipReadBudget = newMemoryBudget(zipMemoryBudget, zipBudgetUnit)

// memoryBudget — взвешенный семафор в токенах фиксированного размера.
// Захват атомарный (all-or-nothing): пока токенов не хватает, запрос не
// удерживает ни одного токена и ждёт освобождения либо отмены контекста.
type memoryBudget struct {
	mu       sync.Mutex
	used     int64
	unit     int64
	capacity int64
	wake     chan struct{}
}

func newMemoryBudget(limit, unit int64) *memoryBudget {
	if unit <= 0 {
		unit = 1
	}
	if limit < unit {
		limit = unit
	}
	n := (limit + unit - 1) / unit
	return &memoryBudget{unit: unit, capacity: n, wake: make(chan struct{})}
}

func (b *memoryBudget) tokensFor(bytes int64) int64 {
	if bytes <= 0 {
		return 0
	}
	return (bytes + b.unit - 1) / b.unit
}

func (b *memoryBudget) acquireTokens(ctx context.Context, n int64) error {
	if n <= 0 {
		return nil
	}
	if n > b.capacity {
		return fmt.Errorf("walk: требуется %d байт, бюджет %d байт", n*b.unit, b.capacity*b.unit)
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		b.mu.Lock()
		if b.used+n <= b.capacity {
			b.used += n
			b.mu.Unlock()
			return nil
		}
		wake := b.wake
		b.mu.Unlock()
		select {
		case <-wake:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (b *memoryBudget) release(n int64) {
	if n <= 0 {
		return
	}
	b.mu.Lock()
	if n > b.used {
		n = b.used
	}
	b.used -= n
	close(b.wake)
	b.wake = make(chan struct{})
	b.mu.Unlock()
}

func (b *memoryBudget) usedTokens() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used
}
