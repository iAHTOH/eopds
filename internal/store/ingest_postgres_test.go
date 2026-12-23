package store

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	meta "github.com/iAHTOH/eopds/internal/media/metadata"
	"github.com/iAHTOH/eopds/internal/platform/config"
)

// Use a migrated PostgreSQL database. The test only writes to session-local tables.
func newPostgresImportTestStore(t testing.TB) *DBStore {
	t.Helper()
	dsn := os.Getenv("EOPDS_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("EOPDS_TEST_POSTGRES_DSN is not set")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	for _, table := range []string{"catalogs", "books", "authors", "genres", "series",
		"book_authors", "book_genres", "book_series", "book_ratings", "users", "settings", "genre_aliases", "legacy_book_genres",
		"downloads", "bookmarks", "book_comments", "bookshelf"} {
		if _, err := db.ExecContext(t.Context(), "CREATE TEMP TABLE "+table+" (LIKE public."+table+" INCLUDING ALL)"); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"genres", "genre_aliases"} {
		if _, err := db.ExecContext(t.Context(), "INSERT INTO pg_temp."+table+" SELECT * FROM public."+table); err != nil {
			t.Fatal(err)
		}
	}
	// LIKE copies indexes and CHECK constraints, but does not copy foreign keys.
	for _, fk := range []struct{ table, column, target string }{
		{"catalogs", "parent_id", "catalogs"},
		{"books", "catalog_id", "catalogs"},
		{"book_authors", "book_id", "books"},
		{"book_authors", "author_id", "authors"},
		{"book_genres", "book_id", "books"},
		{"book_genres", "genre_id", "genres"},
		{"book_series", "book_id", "books"},
		{"book_series", "series_id", "series"},
		{"book_ratings", "book_id", "books"},
		{"book_ratings", "user_id", "users"},
		{"downloads", "book_id", "books"},
		{"bookmarks", "book_id", "books"},
		{"book_comments", "book_id", "books"},
		{"bookshelf", "book_id", "books"},
	} {
		if _, err := db.ExecContext(t.Context(), "ALTER TABLE pg_temp."+fk.table+
			" ADD FOREIGN KEY ("+fk.column+") REFERENCES pg_temp."+fk.target+"(id)"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(t.Context(), "SET search_path = pg_temp"); err != nil {
		t.Fatal(err)
	}
	st := &DBStore{db: db, kind: config.DBPostgres}
	st.initIngestCaches()
	return st
}

func TestPostgresGroupImport(t *testing.T) {
	st := newPostgresImportTestStore(t)
	ctx := t.Context()
	statements := []string{
		"CREATE TEMP TABLE book_insert_sizes (count bigint)",
		`CREATE FUNCTION pg_temp.count_book_insert() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN INSERT INTO book_insert_sizes SELECT count(*) FROM added; RETURN NULL; END $$`,
		`CREATE TRIGGER count_book_insert AFTER INSERT ON books
		REFERENCING NEW TABLE AS added FOR EACH STATEMENT EXECUTE FUNCTION pg_temp.count_book_insert()`,
		"ALTER TABLE book_series ADD CHECK (seq_no >= 0)",
	}
	for _, statement := range statements {
		if _, err := st.db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	book := func(name string) IngestBook {
		return IngestBook{RelPath: ".", Filename: name, Format: "fb2", Title: name, Annotation: "From FB2",
			Restricted: true, Authors: []string{"Author"}, Genres: []string{"sf"}, SeriesTitle: "Series", SeriesIndex: 2}
	}
	first, second := book("one.fb2"), book("two.fb2")
	first.LibRate = 7
	if res, err := st.ImportBooks(ctx, []IngestBook{first, second}); err != nil || res.Created != 2 || res.Errors != 0 {
		t.Fatalf("group insert = %+v, %v", res, err)
	}
	var grouped int64
	if err := st.db.QueryRowContext(ctx, "SELECT max(count) FROM book_insert_sizes").Scan(&grouped); err != nil || grouped != 2 {
		t.Fatalf("group insert statement wrote %d books, want 2 (%v)", grouped, err)
	}
	var id int64
	if err := st.db.QueryRowContext(ctx, "SELECT id FROM books WHERE filename = $1", first.Filename).Scan(&id); err != nil {
		t.Fatal(err)
	}

	first.Annotation, first.AnnotationUnavailable = "", true
	first.Restricted = false
	first.LibRate = 0
	first.Missing = meta.MissingAuthors | meta.MissingLibraryRating
	first.Authors = nil
	first.Genres = []string{"humor", "SF_CYBER_PUNK", "sf_cyberpunk", "unclassified input"}
	first.SeriesTitle, first.SeriesIndex = "Another series", 4
	if res, err := st.ImportBooks(ctx, []IngestBook{first, book("three.fb2")}); err != nil || res.Created != 1 || res.Updated != 1 || res.Errors != 0 {
		t.Fatalf("mixed import = %+v, %v", res, err)
	}
	saved, err := st.GetBook(ctx, id)
	if err != nil || saved.Annotation != "From FB2" || !saved.Restricted ||
		len(saved.Authors) != 1 || saved.Authors[0].Name != "Author" ||
		len(saved.Genres) != 2 || saved.Genres[0].Code != "humor" || saved.Genres[1].Code != "sf_cyberpunk" ||
		len(saved.Series) != 1 || saved.Series[0].Title != "Another series" {
		t.Fatalf("updated book = %+v, %v", saved, err)
	}
	assertPostgresCount(t, ctx, st, "SELECT COUNT(*) FROM book_ratings JOIN books ON books.id = book_id WHERE filename = 'one.fb2' AND score = 7", 1)

	bad, good := book("bad.fb2"), book("good.fb2")
	bad.SeriesIndex = -1
	bad.Authors = []string{"Author of rejected book"}
	good.SeriesTitle = "Series created after rollback"
	if res, err := st.ImportBooks(ctx, []IngestBook{bad, good}); err != nil || res.Created != 1 || res.Errors != 1 ||
		len(res.Failures) != 1 || res.Failures[0].Index != 0 {
		t.Fatalf("group fallback = %+v, %v", res, err)
	}
	assertPostgresCount(t, ctx, st, "SELECT COUNT(*) FROM books WHERE filename = 'bad.fb2'", 0)
	assertPostgresCount(t, ctx, st, "SELECT COUNT(*) FROM authors WHERE full_name = 'Author of rejected book'", 0)
	assertPostgresCount(t, ctx, st, "SELECT COUNT(*) FROM book_series JOIN series ON series.id = series_id WHERE title = 'Series created after rollback'", 1)
	if err := st.verifyBatchIntegrity(ctx); err != nil {
		t.Fatal(err)
	}
}

func assertPostgresCount(t *testing.T, ctx context.Context, st *DBStore, query string, want int64) {
	t.Helper()
	var got int64
	if err := st.db.QueryRowContext(ctx, query).Scan(&got); err != nil || got != want {
		t.Fatalf("%s = %d, want %d (%v)", query, got, want, err)
	}
}

func TestPostgresMissingFormatMetadataPreserved(t *testing.T) {
	checkMissingFormatMetadata(t, newPostgresImportTestStore(t))
}

func TestPostgresLazyDocumentMetadataEnrichesFallback(t *testing.T) {
	checkLazyDocumentEnrichment(t, newPostgresImportTestStore(t))
}

// Ключ содержимого в групповом (PostgreSQL) импорте: записывается,
// а переезд и дубликат разбираются построчным импортом.
func TestPostgresGroupImportContentKey(t *testing.T) {
	st := newPostgresImportTestStore(t)
	ctx := t.Context()
	root := t.TempDir()
	st.libRoot = root

	book := func(dir, name, key string) IngestBook {
		return IngestBook{RelPath: dir, Filename: name, Format: "fb2", Title: name, ContentKey: key}
	}
	if res, err := st.ImportBooks(ctx, []IngestBook{
		book("a", "one.fb2", "k1:one"), book("a", "two.fb2", "k1:two"),
	}); err != nil || res.Created != 2 || res.Errors != 0 {
		t.Fatalf("group import = %+v, %v", res, err)
	}
	var key string
	var id int64
	if err := st.db.QueryRowContext(ctx, "SELECT id, content_key FROM books WHERE filename = $1", "one.fb2").Scan(&id, &key); err != nil {
		t.Fatal(err)
	}
	if key != "k1:one" {
		t.Fatalf("content_key = %q, want k1:one", key)
	}

	// Файл переехал: старого файла в корне нет, значит запись переносится.
	if res, err := st.ImportBooks(ctx, []IngestBook{
		book("b", "moved.fb2", "k1:one"), book("b", "other.fb2", "k1:other"),
	}); err != nil || res.Updated != 1 || res.Created != 1 {
		t.Fatalf("move import = %+v, %v", res, err)
	}
	var movedID int64
	var movedPath string
	if err := st.db.QueryRowContext(ctx, "SELECT id, path FROM books WHERE filename = $1", "moved.fb2").Scan(&movedID, &movedPath); err != nil {
		t.Fatal(err)
	}
	if movedID != id || movedPath != "b" {
		t.Fatalf("переезд не сохранил книгу: id %d -> %d, path %q", id, movedID, movedPath)
	}

	// Дубликат: файл moved.fb2 есть в корне, второй файл с тем же ключом
	// новую книгу не создаёт.
	if err := os.MkdirAll(filepath.Join(root, "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "b", "moved.fb2"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res, err := st.ImportBooks(ctx, []IngestBook{
		book("copy", "dup.fb2", "k1:one"), book("copy", "another.fb2", "k1:another"),
	}); err != nil || res.Created != 1 || res.Updated != 1 {
		t.Fatalf("duplicate import = %+v, %v", res, err)
	}
	var count int64
	if err := st.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM books WHERE content_key = $1", "k1:one").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("ключ k1:one записан у %d книг, ожидалась 1", count)
	}
}

// Схлопывание дубликатов на PostgreSQL: INSERT ... SELECT ... ON CONFLICT
// DO NOTHING и удаление лишней книги в одной транзакции.
func TestPostgresMergeDuplicateBook(t *testing.T) {
	st := newPostgresImportTestStore(t)
	ctx := t.Context()
	res, err := st.ImportBooks(ctx, []IngestBook{
		{RelPath: "a", Filename: "one.fb2", Format: "fb2", Title: "One", ContentKey: "k1:aaa"},
		{RelPath: "b", Filename: "two.fb2", Format: "fb2", Title: "Two", ContentKey: "k1:bbb"},
	})
	if err != nil || res.Created != 2 {
		t.Fatalf("import = %+v, %v", res, err)
	}
	var targetID, dupID int64
	if err := st.db.QueryRowContext(ctx, "SELECT id FROM books WHERE filename = $1", "one.fb2").Scan(&targetID); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, "SELECT id FROM books WHERE filename = $1", "two.fb2").Scan(&dupID); err != nil {
		t.Fatal(err)
	}
	// У дубликата есть жанр и скачивание; ключ у него пока пуст.
	var genreID int64
	if err := st.db.QueryRowContext(ctx, "SELECT id FROM genres LIMIT 1").Scan(&genreID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.ExecContext(ctx, "INSERT INTO book_genres (book_id, genre_id) VALUES ($1, $2)", dupID, genreID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.ExecContext(ctx, "INSERT INTO downloads (book_id, user_id, format) VALUES ($1, NULL, 'fb2')", dupID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.ExecContext(ctx, "UPDATE books SET content_key = '' WHERE id = $1", dupID); err != nil {
		t.Fatal(err)
	}

	dup, err := st.applyContentKey(ctx, dupID, "k1:aaa")
	if err != nil {
		t.Fatal(err)
	}
	if !dup {
		t.Fatal("ожидалось схлопывание дубликата")
	}
	var books, genres, downloads int64
	if err := st.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM books").Scan(&books); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM book_genres WHERE book_id = $1 AND genre_id = $2", targetID, genreID).Scan(&genres); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM downloads WHERE book_id = $1", targetID).Scan(&downloads); err != nil {
		t.Fatal(err)
	}
	if books != 1 || genres != 1 || downloads != 1 {
		t.Fatalf("после схлопывания: books=%d genres=%d downloads=%d", books, genres, downloads)
	}
}
