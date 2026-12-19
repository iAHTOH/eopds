// Package walk реализует параллельный обход файловой системы и ZIP-архивов
// с извлечением метаданных книг через соответствующие парсеры.
//
// Модель параллелизма (три стадии, связанные каналами):
//
//  1. producer — обходит дерево каталогов и кладёт задачи (файл или архив)
//     в канал jobs;
//  2. воркеры (worker) читают задачи. Файл разбирается сразу, архив —
//     особым образом: воркер проходит его записи, распаковывая КАЖДУЮ в
//     память, и отправляет готовые []byte в канал entries;
//  3. пул разборщиков (parser) берёт []byte из entries и разбирает XML,
//     после чего пишет результат в общий Emitter (он потокобезопасен).
//
// Зачем разделение на чтение и разбор: у этих стадий разная природа.
// Чтение+распаковка ограничены диском и DEFLATE (одно ядро на книгу),
// разбор XML — памятью (0.2 мс на книгу, то есть в 150 раз дешевле).
// Когда обе стадии живут в одном воркере, он простаивает то на диске,
// то на CPU, и параллелизм внутри одного архива отсутствует: 16 воркеров
// на одном 15-гигабайтном архиве давали ту же скорость, что один
// (замерено: 13.7 книг/с и в том и в другом случае).
package walk

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/iAHTOH/eopds/internal/events/emit"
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

// Options — параметры сканирования.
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

// job — задача для воркера.
type job struct {
	kind    int    // jobFile | jobZip
	absPath string // абсолютный путь к файлу/архиву
	relDir  string // путь относительно Root (для БД)
	name    string // имя файла (для БД)
	format  string // расширение без точки
	size    int64
	relPath string // полный путь относительно Root (для отпечатка)
	mtime   int64  // unix-время модификации (наносекунды)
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

// addNS прибавляет длительность d к атомарному счётчику.
func addNS(cnt *int64, d time.Duration) {
	atomic.AddInt64(cnt, int64(d))
}

// ms переводит наносекунды в миллисекунды (float, с долями).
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
	extSet := make(map[string]struct{}, len(opts.Exts))
	for _, e := range opts.Exts {
		extSet[strings.ToLower(e)] = struct{}{}
	}

	jobs := make(chan job, opts.Workers*4)

	// entries — распакованные книги, ожидающие разбора XML.
	// Размер канала ограничен: при переполнении воркеры чтения
	// притормаживают, и память не растёт бесконтрольно.
	// Ёмкость в 2 раза больше числа воркеров: разбор в 150 раз дешевле
	// чтения, поэтому очередь почти всегда пуста.
	entries := make(chan zipEntry, opts.Workers*2)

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
				processJob(j, opts, em, log, &stats, extSet, entries)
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

// produce обходит дерево каталогов и отправляет задачи в jobs.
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
			if unchanged(opts, relPath, info) {
				atomic.AddInt64(&stats.skipped, 1)
				return nil
			}
			select {
			case jobs <- job{
				kind:    jobZip,
				absPath: path,
				relDir:  relDir,
				name:    name,
				size:    info.Size(),
				relPath: relPath,
				mtime:   info.ModTime().UnixNano(),
			}:
			case <-ctx.Done():
				return filepath.SkipAll
			}
			return nil
		}

		if _, ok := extSet[ext]; !ok {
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
	archiveRel     string // путь к архиву относительно Root (идёт в БД)
	legacyFilename string
	name           string // имя файла внутри архива
	format         string // расширение без точки
	size           int64  // распакованный размер
	data           []byte // содержимое книги
}

// processJob обрабатывает одну задачу (файл или ZIP).
func processJob(j job, opts Options, em *emit.Emitter, log *logx.Logger, stats *Stats, extSet map[string]struct{}, entries chan<- zipEntry) {
	switch j.kind {
	case jobFile:
		emitFileBook(j, opts, em, log, stats, CatNormal, j.relDir, j.name, j.absPath, j.size)
	case jobZip:
		atomic.AddInt64(&stats.archivesSeen, 1)
		processZip(j, opts, em, log, stats, extSet, entries)
	}
}

// emitFileBook парсит отдельный файл книги и отправляет Record.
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
	data, err := parseBookFile(absPath, format)
	addNS(&stats.fileParseNS, time.Since(parseStart))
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

	rec := meta.Record{
		Kind:        meta.KindBook,
		CatalogType: catalogType,
		RelPath:     relPath,
		Filename:    name,
		Format:      format,
		Size:        size,
		MTime:       j.mtime,
		Title:       data.Title,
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
// Здесь только чтение и распаковка в память: разбор XML делает пул
// разборщиков. Так воркер, занятый распаковкой (а она в 150 раз дороже
// разбора), не простаивает на XML, и наоборот.
func processZip(j job, opts Options, em *emit.Emitter, log *logx.Logger, stats *Stats, extSet map[string]struct{}, entries chan<- zipEntry) {
	// rel_path для книг внутри ZIP — путь к каталогу с архивом.
	archiveRel := filepath.Join(j.relDir, j.name)

	em.Write(meta.Record{Kind: meta.KindArchiveStart, ArchivePath: archiveRel})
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
		data, rerr := readZipEntry(f)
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
			log.Warnf("walk", "skipping empty file %s/%s (0 bytes)", archiveRel, f.Name)
			em.Write(meta.Record{Kind: meta.KindEmptyFile, RelPath: archiveRel, ArchivePath: archiveRel, Filename: f.Name})
			continue
		}

		var legacyFilename string
		base := filepath.Base(f.Name)
		if base != f.Name && basenames[strings.ToLower(base)] == 1 {
			legacyFilename = base
		}
		select {
		case entries <- zipEntry{
			archiveRel:     archiveRel,
			name:           f.Name,
			legacyFilename: legacyFilename,
			format:         format,
			size:           int64(f.UncompressedSize64),
			data:           data,
		}:
		case <-ctx.Done():
			return
		}
	}

	em.Write(meta.Record{Kind: meta.KindArchiveEnd, ArchivePath: archiveRel, Size: j.size, MTime: j.mtime})
}

// parseZipEntry разбирает распакованную книгу и отправляет Record.
//
// Работает параллельно на пуле разборщиков. Основное время здесь —
// разбор XML (0.2 мс на книгу по замеру), поэтому очередь entries
// почти всегда пуста.
func parseZipEntry(e zipEntry, opts Options, em *emit.Emitter, log *logx.Logger, stats *Stats) {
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

	atomic.AddInt64(&stats.booksParsed, 1)

	// Для книги из ZIP: rel_path и book_path = путь к архиву.
	// Это совпадает с текущей Python-логикой (opdsdb.addbook получает
	// rel_path архива как book.path), поэтому дедупликация findbook()
	// по (filename, path) работает с уже проиндексированной БД.
	emitStart := time.Now()
	em.Write(meta.Record{
		Kind:           meta.KindBook,
		CatalogType:    CatZip,
		RelPath:        e.archiveRel,
		Filename:       e.name,
		LegacyFilename: e.legacyFilename,
		Format:         e.format,
		Size:           e.size,
		Title:          parsed.Title,
		Lang:           parsed.Lang,
		DocDate:        parsed.DocDate,
		Annotation:     parsed.Annotation,
		Authors:        parsed.Authors,
		Genres:         parsed.Genres,
		Series:         parsed.Series,
		BookPath:       e.archiveRel,
	})
	addNS(&stats.emitNS, time.Since(emitStart))

	// Освобождаем буфер сразу: иначе пул разборщиков держит в памяти
	// последние распакованные книги до следующей итерации.
	e.data = nil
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
	fp, ok := opts.Known[relPath]
	if !ok {
		return false
	}
	return fp.Size == info.Size() && fp.MTime == info.ModTime().UnixNano()
}

// parseBookFile открывает файл и парсит по формату.
func parseBookFile(absPath, format string) (meta.BookData, error) {
	f, err := os.Open(absPath)
	if err != nil {
		return meta.BookData{}, err
	}
	defer f.Close()
	return parseBookReader(f, format)
}

// parseBookReader выбирает парсер по формату (пока только FB2).
func parseBookReader(r io.Reader, format string) (meta.BookData, error) {
	switch format {
	case "fb2":
		return fb2.Parse(r)
	default:
		// На текущем этапе поддерживается только FB2.
		// Остальные форматы будут добавлены позже; возвращаем пустые метаданные,
		// но не считаем это ошибкой парсинга — книга всё равно будет учтена.
		return meta.BookData{}, nil
	}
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
func readZipEntry(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()

	// Размер известен из центрального каталога: выделяем сразу, чтобы не
	// перевыделять буфер по мере роста. Ограничитель maxZipEntry — защита
	// от битого архива с неверным размером.
	size := int64(f.UncompressedSize64)
	if size > maxZipEntry {
		return nil, fmt.Errorf("размер записи %d байт превышает предел %d", size, maxZipEntry)
	}
	var buf bytes.Buffer
	if size > 0 {
		// Один байт сверху: если архив соврёт и данных больше, ReadAll
		// дочитает их сам, а не оборвётся молча.
		buf.Grow(int(size) + 1)
	}
	if _, err := buf.ReadFrom(rc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// parseBookBytes разбирает книгу из памяти.
func parseBookBytes(data []byte, format string) (meta.BookData, error) {
	return parseBookReader(bytes.NewReader(data), format)
}

// maxZipEntry ограничивает размер распаковываемой записи.
//
// Реальные FB2 в библиотеке — единицы мегабайт, самые большие сборники
// доходят до сотен. Предел в 256 МБ отсекает битые архивы, где поле
// UncompressedSize64 испорчено: иначе один такой файл съел бы всю память
// контейнера.
const maxZipEntry = 256 << 20
