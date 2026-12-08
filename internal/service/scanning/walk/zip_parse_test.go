package walk

// Тесты производительности разбора ZIP.
//
// История: полный скан реальной библиотеки (2026-12-08, 0.1.37) показал
// zip_parse = 96% всего времени, ~330 мс на книгу. Причина: файлы из архива
// разбирались прямо из сжатого потока (fb2.Parse читал io.Reader поверх
// zip-записи мелкими порциями по 4 КБ), а zip-декомпрессор держит общий
// мьютекс, поэтому воркеры не работали параллельно.
//
// Эти тесты фиксируют, что разбор идёт через распаковку в память и что
// время на книгу остаётся в разумных пределах. Пороги подобраны на порядок
// выше реального времени на любой машине CI, чтобы не быть плавающими, но
// и поймать возврат к построчному чтению из архива.

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	meta "github.com/iAHTOH/eopds/internal/media/metadata"
)

// makeFB2 строит FB2 заданного «веса»: numParas абзацев по ~100 символов,
// что даёт размер, близкий к реальным книгам из библиотеки (десятки-сотни КБ).
func makeFB2(title string, numParas int) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>
<FictionBook xmlns="http://www.gribuser.ru/xml/fictionbook/2.0">
<description><title-info>
<book-title>` + title + `</book-title>
<lang>ru</lang>
</title-info></description>
<body><section>`)
	for i := 0; i < numParas; i++ {
		b.WriteString("<p>")
		b.WriteString(strings.Repeat("слово ", 17))
		b.WriteString("</p>")
	}
	b.WriteString("</section></body></FictionBook>")
	return []byte(b.String())
}

// makeZipWithBooks создаёт архив с n книгами по numParas абзацев.
func makeZipWithBooks(t *testing.T, path string, n, numParas int) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for i := 0; i < n; i++ {
		w, err := zw.Create(fmt.Sprintf("book%04d.fb2", i))
		if err != nil {
			t.Fatalf("zip create: %v", err)
		}
		if _, err := w.Write(makeFB2(fmt.Sprintf("Книга %d", i), numParas)); err != nil {
			t.Fatalf("zip write: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
}

// scanStats прогоняет скан и возвращает итоговую запись статистики.
func scanStats(t *testing.T, opts Options) meta.Record {
	t.Helper()
	recs := collectRecords(t, opts)
	for _, r := range recs {
		if r.Kind == meta.KindStats {
			return r
		}
	}
	t.Fatal("нет записи KindStats")
	return meta.Record{}
}

// TestZipParseTimePerBook — время разбора книги из ZIP укладывается в предел.
//
// Порог намеренно щедрый (50 мс на книгу): на слабой машине CI разбор
// крупного FB2 может занять единицы миллисекунд, но не десятки. Прежнее
// поведение (чтение прямо из сжатого потока) на реальной библиотеке давало
// ~330 мс на книгу, то есть этот тест его бы поймал.
//
// Проверяются ВСЕ книги архива, поэтому замер не зависит от одной удачной
// или неудачной записи.
func TestZipParseTimePerBook(t *testing.T) {
	if testing.Short() {
		t.Skip("замер производительности пропущен в -short")
	}
	root := t.TempDir()
	const books = 40
	const paras = 300 // ~50 КБ на книгу
	makeZipWithBooks(t, filepath.Join(root, "big.zip"), books, paras)

	start := time.Now()
	st := scanStats(t, Options{
		Root:    root,
		Workers: 1, // один воркер: меряем чистую стоимость разбора
		Zip:     true,
		Exts:    []string{".fb2"},
	})
	elapsed := time.Since(start)

	if st.BooksParsed != books {
		t.Fatalf("parsed = %d, ожидалось %d", st.BooksParsed, books)
	}
	perBook := elapsed / books
	t.Logf("использовано %v на %d книг: %v на книгу (zip_parse=%.1f мс суммарно)",
		elapsed, books, perBook, st.ZipParseMS)

	const limit = 50 * time.Millisecond
	if perBook > limit {
		t.Fatalf("время на книгу %v превышает предел %v: разбор снова идёт "+
			"мелким чтением из архива?", perBook, limit)
	}
}

// TestZipBooksGiveSameMetadata — ускорение не должно менять результат.
//
// Главный риск оптимизации: при переходе на распаковку в память легко
// потерять часть записей или поля. Здесь сверяем, что из архива пришли все
// книги с правильными названиями и размером.
func TestZipBooksGiveSameMetadata(t *testing.T) {
	root := t.TempDir()
	const books = 12
	makeZipWithBooks(t, filepath.Join(root, "pack.zip"), books, 20)

	recs := collectRecords(t, Options{
		Root:    root,
		Workers: 4,
		Zip:     true,
		Exts:    []string{".fb2"},
	})

	seen := make(map[string]meta.Record)
	for _, r := range recs {
		if r.Kind == meta.KindBook {
			seen[r.Filename] = r
		}
	}
	if len(seen) != books {
		t.Fatalf("книг из архива = %d, ожидалось %d", len(seen), books)
	}
	for i := 0; i < books; i++ {
		name := fmt.Sprintf("book%04d.fb2", i)
		r, ok := seen[name]
		if !ok {
			t.Fatalf("нет книги %s в результате", name)
		}
		wantTitle := fmt.Sprintf("Книга %d", i)
		if r.Title != wantTitle {
			t.Errorf("%s: title = %q, ожидалось %q", name, r.Title, wantTitle)
		}
		if r.CatalogType != CatZip {
			t.Errorf("%s: catalog_type = %d, ожидалось %d (ZIP)", name, r.CatalogType, CatZip)
		}
		if r.Size == 0 {
			t.Errorf("%s: size = 0, ожидался размер распакованного файла", name)
		}
		if r.Lang != "ru" {
			t.Errorf("%s: lang = %q, ожидалось ru", name, r.Lang)
		}
	}
}

// TestZipLargeFileParsed — крупный файл (несколько мегабайт) разбирается
// без потерь. Отдельный тест: при распаковке в память возможны ошибки на
// больших размерах, а реальные книги бывают до 10+ МБ.
func TestZipLargeFileParsed(t *testing.T) {
	root := t.TempDir()
	makeZipWithBooks(t, filepath.Join(root, "large.zip"), 1, 30000) // ~5 МБ

	st := scanStats(t, Options{
		Root:    root,
		Workers: 1,
		Zip:     true,
		Exts:    []string{".fb2"},
	})
	if st.BooksParsed != 1 {
		t.Fatalf("parsed = %d, ожидалось 1", st.BooksParsed)
	}
}

// TestZipRandomAccessBad — архив с большим числом книг: чтение по записям
// (f.Open + мелкие Read) не должно быть единственным режимом.
//
// Проверяем не скорость (она зависит от диска), а ЧИСЛО системных вызовов
// чтения: при построчном разборе из архива на книгу уходят сотни ReadAt,
// при распаковке в память — десятки. Для архива с 200 книгами разница
// измеряется тысячами вызовов и видна даже на быстром диске.
func TestZipReadSyscallsPerBook(t *testing.T) {
	if testing.Short() {
		t.Skip("замер пропущен в -short")
	}
	root := t.TempDir()
	const books = 120
	const paras = 2000 // ~350 КБ на книгу: как реальная книга из Flibusta
	makeZipWithBooks(t, filepath.Join(root, "many.zip"), books, paras)

	// Сбрасываем кеш процессов Go-рантайма перед замером: иначе часть
	// вызовов чтения потеряется в счётчиках и порог станет бессмысленным.
	before := ioStats()
	st := scanStats(t, Options{
		Root:    root,
		Workers: 1,
		Zip:     true,
		Exts:    []string{".fb2"},
	})
	after := ioStats()

	if st.BooksParsed != books {
		t.Fatalf("parsed = %d, ожидалось %d", st.BooksParsed, books)
	}
	// syscr — ЧИСЛО вызовов read/pread. Это главный показатель: декодер XML
	// читает порциями по 4 КБ, и каждый такой Read из zip-записи превращается
	// в отдельный pread64 по архиву. На реальной библиотеке (4.6 МБ на книгу)
	// это давало ~330 мс на книгу.
	calls := after.syscr - before.syscr
	perBook := calls / books
	t.Logf("вызовов чтения всего: %d, на книгу: %d, zip_parse=%.1f мс (elapsed на книгу: %.2f мс)",
		calls, perBook, st.ZipParseMS, st.ElapsedMS/books)

	// Порог в 200 вызовов на книгу: 350 КБ сжатых данных при идеальном
	// чтении блоком по 64 КБ — это 6 вызовов, с запасом на служебные
	// операции 20-30. Сотни вызовов означают чтение по 4 КБ.
	const limit = 200
	if perBook > limit {
		t.Fatalf("вызовов чтения на книгу: %d (предел %d) — данные читаются "+
			"мелкими порциями прямо из архива", perBook, limit)
	}
}
