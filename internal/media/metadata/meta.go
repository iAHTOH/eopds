// Package meta описывает контракт обмена между Go-сканером и Python-адаптером.
//
// Обмен идёт построчно в формате JSON Lines (по одному объекту на строку)
// через stdout. Логи и диагностика — отдельно, в stderr (см. пакет logx),
// чтобы не смешивать с потоком данных.
//
// Формат намеренно «плоский» и стабильный: Python-сторона читает строки
// и вызывает существующую ORM-логику (opdsdb.addbook/addauthor/...).
// Здесь НЕТ ничего про БД — только извлечённые из файлов метаданные.
package meta

// RecordKind — тип записи в потоке JSON Lines.
type RecordKind string

const (
	// KindBook — одна распознанная книга (файл на диске или запись в ZIP).
	KindBook RecordKind = "book"
	// KindArchiveStart — начало обработки ZIP-архива.
	KindArchiveStart RecordKind = "archive_start"
	// KindArchiveEnd — завершение обработки ZIP-архива.
	KindArchiveEnd RecordKind = "archive_end"
	// KindError — некритичная ошибка по конкретному файлу/архиву.
	KindError RecordKind = "error"
	// KindEmptyFile — файл книги размером 0 байт, пропущенный при сканировании.
	KindEmptyFile RecordKind = "empty_file"
	// KindStats — итоговая статистика по завершении сканирования.
	KindStats RecordKind = "stats"
)

// Fingerprint — отпечаток файла для инкрементального скана.
// Size — размер в байтах, MTime — unix-время модификации в наносекундах.
type Fingerprint struct {
	Size  int64 `json:"size"`
	MTime int64 `json:"mtime"`
}

// Series — информация о серии (если книга входит в серию).
type Series struct {
	Title string `json:"title,omitempty"`
	Index int    `json:"index,omitempty"`
}

// BookData — метаданные книги, извлечённые парсером конкретного формата
// (например, FB2). Это внутренний результат парсера, который затем
// превращается в Record{Kind: KindBook}.
type BookData struct {
	Title      string
	Lang       string
	DocDate    string
	Annotation string
	Genres     []string
	Authors    []string
	Series     *Series
	// Translator — имя переводчика из <document-info>/<translator>.
	// Пусто у книг без перевода. Лежит в той же секции <description>,
	// которую парсер читает до раннего выхода по её закрытии, поэтому
	// получение переводчика не стоит ни одного лишнего чтения файла.
	Translator string
}

// MissingFields marks fields which the source cannot authoritatively update.
type MissingFields uint8

const (
	MissingAuthors MissingFields = 1 << iota
	MissingGenres
	MissingSeries
	MissingRestriction
	MissingLibraryRating
)

// Record — одна строка потока JSON Lines.
//
// Поля partially опускаются (omitempty), чтобы поток был компактным.
// Поле Kind всегда присутствует.
type Record struct {
	Kind RecordKind `json:"kind"`

	// --- Поля для KindBook ---
	// CatalogType: 0=обычный каталог (dir), 1=ZIP, 2=INPX/INP.
	CatalogType int `json:"catalog_type,omitempty"`
	// RelPath — путь относительно EOPDS_ROOT_LIB.
	// Для файла на диске это каталог, в котором лежит книга.
	// Для книги в ZIP это путь к каталогу с архивом.
	RelPath              string        `json:"rel_path,omitempty"`
	Filename             string        `json:"filename,omitempty"`
	LegacyFilename       string        `json:"legacy_filename,omitempty"`
	Missing              MissingFields `json:"missing_fields,omitempty"`
	RestrictExistingOnly bool          `json:"restrict_existing_only,omitempty"`
	Format               string        `json:"format,omitempty"`
	Size                 int64         `json:"size,omitempty"`
	// MTime — unix-время модификации файла/архива в наносекундах (инкрем. скан).
	MTime int64 `json:"mtime,omitempty"`

	Title      string `json:"title,omitempty"`
	Lang       string `json:"lang,omitempty"`
	DocDate    string `json:"docdate,omitempty"`
	Annotation string `json:"annotation,omitempty"`

	Authors []string `json:"authors,omitempty"`
	Genres  []string `json:"genres,omitempty"`
	Series  *Series  `json:"series,omitempty"`

	// BookPath — путь для БД (для записи book.path).
	// Для файла на диске совпадает с RelPath; для ZIP это путь к архиву
	// (как в текущем Python-сканере: book.path = путь к .zip).
	BookPath string `json:"book_path,omitempty"`

	// LibRate — рейтинг книги из INPX (LIBRATE 0..5), переведённый в шкалу
	// 0..10 (LIBRATE*2). 0 — нет оценки. Хранится отдельно от оценок
	// пользователей (системная оценка библиотеки).
	LibRate int `json:"lib_rate,omitempty"`

	// Restricted — книга с ограниченным доступом: карточка видна, но
	// скачивание разрешено только пользователям с соответствующим правом.
	// Заполняется для книг, изъятых из публичного каталога (DEL=1 в INPX),
	// у которых нет живой копии в библиотеке.
	Restricted bool `json:"restricted,omitempty"`

	// --- Поля для KindArchiveStart/End ---
	ArchivePath string `json:"archive_path,omitempty"`

	// --- Поля для KindError ---
	Error string `json:"error,omitempty"`

	// --- Поля для KindStats ---
	BooksFound   int64   `json:"books_found,omitempty"`
	BooksParsed  int64   `json:"books_parsed,omitempty"`
	ArchivesSeen int64   `json:"archives_seen,omitempty"`
	BadBooks     int64   `json:"bad_books,omitempty"`
	BadArchives  int64   `json:"bad_archives,omitempty"`
	ElapsedMS    float64 `json:"elapsed_ms,omitempty"`
	Workers      int     `json:"workers,omitempty"`
	// Skipped — сколько файлов/архивов пропущено как неизменившиеся.
	Skipped int64 `json:"skipped,omitempty"`

	// --- Замеры времени (диагностика производительности) ---
	// Нужны, чтобы оптимизировать по фактам, а не по догадкам: видно,
	// упирается ли скан в доступ к архиву, в разбор XML или в передачу
	// записей потребителю. Суммируются по всем воркерам, поэтому могут
	// превышать ElapsedMS при параллельной работе.
	ZipOpenMS  float64 `json:"zip_open_ms,omitempty"`
	ZipParseMS float64 `json:"zip_parse_ms,omitempty"`
	// Разбивка zip_parse: чтение+распаковка записи в память и разбор XML.
	// Нужна для диагностики: если zip_read >> xml_parse, упор в диск;
	// если наоборот — в парсер метаданных.
	ZipReadMS   float64 `json:"zip_read_ms,omitempty"`
	XMLParseMS  float64 `json:"xml_parse_ms,omitempty"`
	FileParseMS float64 `json:"file_parse_ms,omitempty"`
	EmitMS      float64 `json:"emit_ms,omitempty"`
}
