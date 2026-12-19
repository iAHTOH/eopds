// Package inpxadapter превращает записи INPX во внутренние записи сканера.
//
// INPX-индекс содержит метаданные книги (авторы, жанры, заголовок, серия,
// файл, размер, дата, язык, рейтинг библиотеки), но не содержит аннотации
// и текста книги. Поэтому здесь формируется meta.Record с CatalogType=INPX:
// путь книги — путь к ZIP-архиву с файлами, filename — FILE.EXT.
//
// Рейтинг библиотеки (LIBRATE 0..5) переводится в нашу шкалу 0..10 как
// LIBRATE*2 и уходит отдельным полем (LibRate), чтобы вызывающая сторона
// сохранила его как «системную» оценку, не путая с оценками пользователей.
package inpxadapter

import (
	"path"
	"strings"

	meta "github.com/iAHTOH/eopds/internal/media/metadata"
	"github.com/iAHTOH/eopds/internal/service/scanning/inpx"
	"github.com/iAHTOH/eopds/internal/service/scanning/walk"
)

// Book — книга, готовая к записи в поток сканера (meta.Record) и к импорту.
type Book struct {
	Missing     meta.MissingFields
	RelPath     string   // каталог с INPX-архивом относительно корня скана
	ArchivePath string   // путь к INPX-архиву относительно корня скана
	BookPath    string   // путь к ZIP-архиву с файлами книги (book.path)
	Filename    string   // FILE + "." + EXT
	Format      string   // EXT (fb2, pdf, ...)
	Size        int64    // размер файла внутри ZIP (может быть 0)
	Title       string   // заголовок (если пуст — имя файла)
	Lang        string   // код языка (ru, en, ...)
	DocDate     string   // дата добавления в библиотеку
	Authors     []string // полные имена авторов
	Genres      []string // коды жанров
	SeriesTitle string   // серия
	SeriesIndex int      // номер в серии
	LibRate     int      // рейтинг библиотеки в шкале 0..10 (LIBRATE*2)
	// Deleted — запись помечена в индексе как удалённая (DEL=1).
	// Такие книги не импортируются: в коллекции Flibusta это ~16% строк,
	// которые остаются в индексе после чистки библиотеки.
	Deleted bool
}

// Adapt превращает запись INPX в Book.
//
// relDir и archiveName описывают положение INPX-архива относительно корня
// сканирования; dataDir — путь к каталогу с ZIP-архивами книг относительно
// корня (в библиотеке Flibusta это подкаталог с именем из EXT, например
// "fb2"). Если dataDir пуст, считается, что архивы лежат рядом с INPX.
func Adapt(e inpx.Entry, relDir, archiveName, dataDir string) Book {
	b := Book{
		Missing:     e.Missing,
		RelPath:     relDir,
		ArchivePath: joinRel(relDir, archiveName),
		Filename:    fileName(e),
		Format:      e.Ext,
		Size:        e.Size,
		Title:       strings.TrimSpace(e.Title),
		Lang:        e.Lang,
		DocDate:     e.Date,
		Authors:     e.Authors,
		Genres:      e.Genres,
		SeriesTitle: e.Series,
		SeriesIndex: e.SeqNo,
		LibRate:     e.LibRate * 2,
		Deleted:     e.Deleted,
	}
	// Путь к ZIP-архиву с файлами книги.
	//
	// Архив определяется именем .inp-файла, из которого прочитана строка
	// индекса: строки из "d.fb2-009373-367300.inp" лежат в
	// "d.fb2-009373-367300.zip". Поля FILE и LIBID к имени архива отношения
	// не имеют (оба равны номеру книги внутри архива, например 110119),
	// хотя раньше путь строился именно из них и вёл в несуществующий файл.
	//
	// Так же это делает sopds: если в структуре индекса нет FOLDER, он
	// подставляет имя .inp-файла с расширением .zip.
	zipName := e.Archive
	if zipName == "" {
		// Запасной вариант для индексов без имени .inp (например,
		// одиночный .inp, прочитанный через ReadFile): пытаемся взять FILE.
		zipName = strings.TrimSpace(e.File)
		if zipName == "" {
			zipName = e.LibID
		}
	}
	if zipName != "" && e.Ext != "" && !strings.HasSuffix(strings.ToLower(zipName), ".zip") {
		zipName += ".zip"
	}
	b.BookPath = joinRel(joinRel(relDir, dataDir), zipName)
	if b.Title == "" {
		b.Title = b.Filename
	}
	return b
}

// fileName собирает имя файла книги из FILE и EXT.
func fileName(e inpx.Entry) string {
	f := strings.TrimSpace(e.File)
	if f == "" {
		f = strings.TrimSpace(e.LibID)
	}
	if f == "" {
		return ""
	}
	if e.Ext != "" {
		f += "." + e.Ext
	}
	return f
}

// joinRel склеивает компоненты относительного пути, пропуская пустые и ".".
func joinRel(parts ...string) string {
	var out []string
	for _, p := range parts {
		p = strings.Trim(strings.ReplaceAll(p, "\\", "/"), "/")
		if p == "" || p == "." {
			continue
		}
		out = append(out, p)
	}
	return path.Join(out...)
}

// Record превращает Book в запись потока сканера (meta.Record KindBook).
// CatalogType — walk.CatINPX.
func (b Book) Record() meta.Record {
	var series *meta.Series
	if strings.TrimSpace(b.SeriesTitle) != "" {
		series = &meta.Series{Title: b.SeriesTitle, Index: b.SeriesIndex}
	}
	return meta.Record{
		Kind:        meta.KindBook,
		Missing:     b.Missing,
		CatalogType: walk.CatINPX,
		RelPath:     b.RelPath,
		Filename:    b.Filename,
		Format:      b.Format,
		Size:        b.Size,
		Title:       b.Title,
		Lang:        b.Lang,
		DocDate:     b.DocDate,
		Authors:     b.Authors,
		Genres:      b.Genres,
		Series:      series,
		BookPath:    b.BookPath,
		LibRate:     b.LibRate,
	}
}
