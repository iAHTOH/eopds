package scansvc

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/service/scanning/walk"
	"github.com/iAHTOH/eopds/internal/store"
)

func reviewFB2(title string) string {
	return "<?xml version=\"1.0\"?><FictionBook><description><title-info><book-title>" +
		title + "</book-title></title-info></description></FictionBook>"
}

func reviewFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func reviewArchive(t *testing.T, path string, contents map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for name, text := range contents {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, text); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func reviewRun(t *testing.T, st store.Store, opts Options) Result {
	t.Helper()
	res, err := Run(context.Background(), st, opts)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestIncompleteZipIsRetried(t *testing.T) {
	root := t.TempDir()
	st := newScanStore(t)
	reviewArchive(t, filepath.Join(root, "shelf.zip"), map[string]string{
		"valid.fb2": reviewFB2("Valid book"),
		"bad.fb2":   strings.Replace(reviewFB2("Valid except version"), "1.0", "1.99", 1),
	})
	opts := Options{Roots: []string{root}, Workers: 2, Zip: true, Exts: []string{".fb2"}}
	first, second := reviewRun(t, st, opts), reviewRun(t, st, opts)
	t.Logf("first: created=%d errors=%d; repeat: skipped=%d errors=%d",
		first.BooksCreated, first.ImportErrors, second.Skipped, second.ImportErrors)
	if first.BooksCreated != 1 || first.ImportErrors != 1 || second.Skipped != 0 || second.ImportErrors != 1 {
		t.Fatal("an incomplete archive must be retried")
	}
}

func TestLargeFB2DoesNotPreventZipCheckpoint(t *testing.T) {
	root := t.TempDir()
	st := newScanStoreWithRoot(t, root)
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	small, err := zw.Create("small.fb2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(small, reviewFB2("Рассказ")); err != nil {
		t.Fatal(err)
	}
	large, err := zw.Create("books/large.fb2")
	if err != nil {
		t.Fatal(err)
	}
	const head = `<FictionBook><description><title-info><book-title>Атлас</book-title><lang>ru</lang></title-info></description><body><section><p>`
	const tail = `</p></section></body></FictionBook>`
	if _, err := io.WriteString(large, head); err != nil {
		t.Fatal(err)
	}
	// Книга больше всего бюджета распаковки ZIP (128 МиБ).
	const bodyMiB = 137
	block := bytes.Repeat([]byte("A"), 1<<20)
	for range bodyMiB {
		if _, err := large.Write(block); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := io.WriteString(large, tail); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "shelf.zip"), archive.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}

	opts := Options{Roots: []string{root}, Workers: 2, Zip: true}
	first, second := reviewRun(t, st, opts), reviewRun(t, st, opts)
	if first.BooksCreated != 2 || first.ImportErrors != 0 || second.Skipped != 1 || second.BooksFound != 0 || second.ImportErrors != 0 {
		t.Fatalf("первый скан: %+v; повторный: %+v", first, second)
	}
	book, err := st.GetBook(t.Context(), bookIDByTitle(t, st, "Атлас"))
	if err != nil {
		t.Fatal(err)
	}
	wantSize := int64(len(head) + bodyMiB*len(block) + len(tail))
	if book.SizeBytes != wantSize || book.Filename != "books/large.fb2" || book.Lang != "ru" {
		t.Fatalf("неверные данные большой книги: %+v", book)
	}
}

type reviewFailedRecordStore struct {
	store.Store
	failed bool
}

func (s *reviewFailedRecordStore) ImportBooks(ctx context.Context, b []store.IngestBook) (store.BatchResult, error) {
	if !s.failed {
		s.failed = true
		return store.BatchResult{Errors: int64(len(b))}, nil
	}
	return s.Store.ImportBooks(ctx, b)
}

func TestFailedFileImportIsRetried(t *testing.T) {
	root := t.TempDir()
	reviewFile(t, filepath.Join(root, "book.fb2"), reviewFB2("Book never imported"))
	st := &reviewFailedRecordStore{Store: newScanStore(t)}
	opts := Options{Roots: []string{root}, Workers: 1, Exts: []string{".fb2"}}
	first, second := reviewRun(t, st, opts), reviewRun(t, st, opts)
	t.Logf("first: created=%d errors=%d; repeat: created=%d skipped=%d", first.BooksCreated, first.ImportErrors, second.BooksCreated, second.Skipped)
	if first.ImportErrors != 1 || second.BooksCreated != 1 || second.Skipped != 0 {
		t.Fatal("an unsuccessful DB import must be retried")
	}
}

func TestFailedForcedImportInvalidatesOldCheckpoint(t *testing.T) {
	root := t.TempDir()
	reviewFile(t, filepath.Join(root, "book.fb2"), reviewFB2("Book"))
	st := newScanStore(t)
	opts := Options{Roots: []string{root}, Workers: 1, Exts: []string{".fb2"}}
	if result := reviewRun(t, st, opts); result.BooksCreated != 1 {
		t.Fatalf("initial import: %+v", result)
	}
	opts.FullRescan = true
	if result := reviewRun(t, &reviewFailedRecordStore{Store: st}, opts); result.ImportErrors != 1 {
		t.Fatalf("forced import: %+v", result)
	}
	opts.FullRescan = false
	if result := reviewRun(t, st, opts); result.Skipped != 0 || result.BooksUpdated != 1 {
		t.Fatalf("old fingerprint prevented a retry: %+v", result)
	}
}

func TestIndependentRootsKeepDistinctBooksAndFingerprints(t *testing.T) {
	firstRoot, secondRoot := t.TempDir(), t.TempDir()
	reviewFile(t, filepath.Join(firstRoot, "same.fb2"), reviewFB2("First physical book"))
	reviewFile(t, filepath.Join(secondRoot, "same.fb2"), reviewFB2("Second physical book"))
	st := newScanStore(t)
	opts := Options{Roots: []string{firstRoot, secondRoot}, Workers: 1, Exts: []string{".fb2"}}
	result := reviewRun(t, st, opts)
	if result.BooksCreated != 2 || result.BooksUpdated != 0 {
		t.Fatalf("expected distinct books: %+v", result)
	}
	for _, title := range []string{"First physical book", "Second physical book"} {
		assertBookSource(t, st, title)
	}
	opts.Roots = []string{secondRoot, firstRoot}
	repeated := reviewRun(t, st, opts)
	if repeated.Skipped != 2 || repeated.BooksFound != 0 {
		t.Fatalf("fingerprints changed after reordering roots: %+v", repeated)
	}
}

func TestZipEntriesKeepFullPath(t *testing.T) {
	root := t.TempDir()
	reviewArchive(t, filepath.Join(root, "shelf.zip"), map[string]string{
		"first/same.fb2":  reviewFB2("First physical archive book"),
		"second/same.fb2": reviewFB2("Second physical archive book"),
	})
	st := newScanStore(t)
	result := reviewRun(t, st, Options{Roots: []string{root}, Workers: 1, Zip: true, Exts: []string{".fb2"}})
	if result.BooksCreated != 2 || result.BooksUpdated != 0 {
		t.Fatalf("expected distinct entries: %+v", result)
	}
	for _, title := range []string{"First physical archive book", "Second physical archive book"} {
		assertBookSource(t, st, title)
	}
}

func TestUpdateReplacesLinksAndPreservesRestriction(t *testing.T) {
	st := newScanStore(t)
	ctx := context.Background()
	book := store.IngestBook{RelPath: ".", Filename: "book.fb2", Title: "Book", Format: "fb2",
		CatalogType: walk.CatINPX, Restricted: true, Authors: []string{"Old Author"}, Genres: []string{"sf"}, SeriesTitle: "Old", SeriesIndex: 1}
	first, err := st.ImportBook(ctx, book)
	if err != nil {
		t.Fatal(err)
	}
	book.CatalogType = walk.CatNormal
	book.Restricted = false
	book.Authors, book.Genres, book.SeriesTitle, book.SeriesIndex = []string{"New Author"}, []string{"adventure"}, "New", 2
	if _, err := st.ImportBook(ctx, book); err != nil {
		t.Fatal(err)
	}
	after, err := st.GetBook(ctx, first.BookID)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("after update: restricted=%v authors=%v genres=%v series=%v", after.Restricted, after.Authors, after.Genres, after.Series)
	if !after.Restricted || len(after.Authors) != 1 || after.Authors[0].Name != "New Author" ||
		len(after.Genres) != 1 || after.Genres[0].Code != "adventure" || len(after.Series) != 1 || after.Series[0].Title != "New" {
		t.Fatalf("unexpected updated book: %+v", after)
	}
}

func TestInvalidINPXRecordIsReported(t *testing.T) {
	root := t.TempDir()
	st := newScanStore(t)
	line := strings.Join([]string{"Author:", "sf:", "Valid index book", "", "0", "book", "20", "book", "0", "fb2", "2020-01-01", "ru", "0", ""}, "\x04")
	reviewArchive(t, filepath.Join(root, "index.inpx"), map[string]string{"books.inp": line + "\ninvalid short row\n"})
	reviewFile(t, filepath.Join(root, "standalone.fb2"), reviewFB2("Book outside index"))
	var reported int
	res := reviewRun(t, st, Options{Roots: []string{root}, Workers: 1, Zip: true, Exts: []string{".fb2"}, UseINPX: true,
		OnError: func(_, _, _ string) { reported++ }})
	t.Logf("partial index: created=%d errors=%d events=%d", res.BooksCreated, res.ImportErrors, reported)
	if res.BooksCreated != 1 || res.ImportErrors != 1 || reported != 1 {
		t.Fatalf("missing INPX error: %+v, events=%d", res, reported)
	}
}

func TestScanClassifiesGenresFromFB2AndINPX(t *testing.T) {
	ctx := t.Context()
	root, indexRoot := t.TempDir(), t.TempDir()
	st := newScanStore(t)
	fb2 := strings.Replace(reviewFB2("FB2 genres"), "<book-title>",
		"<genre>SF_CYBER_PUNK</genre><genre>sf_cyberpunk</genre><genre>humor</genre><book-title>", 1)
	reviewFile(t, filepath.Join(root, "multiple.fb2"), fb2)
	reviewFile(t, filepath.Join(root, "empty.fb2"), strings.Replace(reviewFB2("Without a genre"),
		"<book-title>", "<genre>not a genre code</genre><book-title>", 1))
	if result := reviewRun(t, st, Options{Roots: []string{root}, Workers: 1, Exts: []string{".fb2"}}); result.BooksCreated != 2 {
		t.Fatalf("FB2 import: %+v", result)
	}
	line := strings.Join([]string{"Author:", "humor:sf_cyber_punk:", "INPX genres", "", "0", "record", "20", "record", "0", "fb2", "2020-01-01", "ru", "0", ""}, "\x04")
	reviewArchive(t, filepath.Join(indexRoot, "index.inpx"), map[string]string{"books.inp": line + "\n"})
	if result := reviewRun(t, st, Options{Roots: []string{indexRoot}, Workers: 1, UseINPX: true}); result.BooksCreated != 1 {
		t.Fatalf("INPX import: %+v", result)
	}
	for title, want := range map[string]string{
		"FB2 genres": "humor,sf_cyberpunk", "INPX genres": "humor,sf_cyberpunk", "Without a genre": store.UnknownGenreCode,
	} {
		page, err := st.SearchBooks(ctx, title, 1, 10)
		if err != nil || len(page.Items) != 1 {
			t.Fatalf("find %q: %+v %v", title, page, err)
		}
		var codes []string
		for _, genre := range page.Items[0].Genres {
			codes = append(codes, genre.Code)
		}
		if got := strings.Join(codes, ","); got != want {
			t.Fatalf("%s genres = %s, want %s", title, got, want)
		}
	}
}

func TestSourceErrorsReportPath(t *testing.T) {
	root := t.TempDir()
	st := newScanStore(t)
	base := Options{Roots: []string{filepath.Join(root, "missing")}, Workers: 1, Zip: true, Exts: []string{".fb2"}}
	res := reviewRun(t, st, base)
	t.Logf("missing root reports errors=%d created=%d", res.ImportErrors, res.BooksCreated)
	if res.ImportErrors != 1 {
		t.Fatalf("missing root should report an error: %+v", res)
	}
	reviewFile(t, filepath.Join(root, "broken.zip"), "not a zip")
	base.Roots = []string{root}
	var args []string
	base.OnError = func(rel, file, _ string) { args = append(args, rel, file) }
	res = reviewRun(t, st, base)
	t.Logf("unreadable ZIP reports errors=%d, path arguments=%q", res.ImportErrors, args)
	if res.ImportErrors != 1 || len(args) != 2 || !strings.HasSuffix(args[0], "/broken.zip") || args[1] != "" {
		t.Fatalf("lost archive path: %q", args)
	}
}

func TestINPXWithOnlyExcludedBooksDoesNotFallBack(t *testing.T) {
	root := t.TempDir()
	st := newScanStore(t)
	line := strings.Join([]string{"Author:", "sf:", "Excluded book", "", "0", "book", "20", "book", "1", "fb2", "2020-01-01", "ru", "0", ""}, "\x04")
	reviewArchive(t, filepath.Join(root, "index.inpx"), map[string]string{"books.inp": line + "\n"})
	reviewArchive(t, filepath.Join(root, "books.zip"), map[string]string{"book.fb2": reviewFB2("Excluded book")})
	opts := Options{Roots: []string{root}, Workers: 1, Zip: true, Exts: []string{".fb2"}, UseINPX: true}
	res := reviewRun(t, st, opts)
	if res.BooksCreated != 0 || res.ImportErrors != 0 {
		t.Fatalf("excluded book was imported: %+v", res)
	}
	opts.UseINPX = false
	if res := reviewRun(t, st, opts); res.BooksCreated != 1 {
		t.Fatalf("setup: %+v", res)
	}
	opts.UseINPX = true
	res = reviewRun(t, st, opts)
	page, err := st.SearchBooks(context.Background(), "Excluded book", 1, 10)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("existing excluded book not found: %+v, %v", page, err)
	}
	ctx := context.Background()
	id := page.Items[0].ID
	if book, err := st.GetBook(ctx, id); err != nil || !book.Restricted {
		t.Fatalf("existing excluded book is unrestricted: %+v, %v", book, err)
	}
	if res.BooksUpdated != 1 {
		t.Fatalf("expected restriction update: %+v", res)
	}
	opts.UseINPX = false
	opts.FullRescan = true
	reviewRun(t, st, opts)
	if book, err := st.GetBook(ctx, id); err != nil || !book.Restricted {
		t.Fatalf("walk cleared the restriction: %+v, %v", book, err)
	}
}

func TestSkipCountIncludesAllRoots(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	reviewFile(t, filepath.Join(first, "first.fb2"), reviewFB2("First"))
	reviewFile(t, filepath.Join(second, "second.fb2"), reviewFB2("Second"))
	st := newScanStore(t)
	opts := Options{Roots: []string{first, second}, Workers: 1, Exts: []string{".fb2"}}
	reviewRun(t, st, opts)
	result := reviewRun(t, st, opts)
	t.Logf("repeat of two unchanged files in two roots: skipped=%d", result.Skipped)
	if result.Skipped != 2 {
		t.Fatalf("want two skipped files: %+v", result)
	}
}

func assertBookSource(t *testing.T, st store.Store, title string) {
	t.Helper()
	ctx := context.Background()
	found, err := st.SearchBooks(ctx, title, 1, 10)
	if err != nil || len(found.Items) != 1 {
		t.Fatalf("search %q: %+v, %v", title, found, err)
	}
	bookFile, err := st.BookFile(ctx, found.Items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	defer bookFile.Reader.Close()
	data, err := io.ReadAll(bookFile.Reader)
	if err != nil || !strings.Contains(string(data), title) {
		t.Fatalf("wrong book for %q: %v", title, err)
	}
}

func TestLegacyNestedZipKeepsBookID(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	cfg := config.Config{DBType: config.DBSQLite, DBPath: filepath.Join(t.TempDir(), "library.db"), RootLib: root}
	st, err := store.Open(ctx, cfg, nopLogger{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	reviewArchive(t, filepath.Join(root, "collection.zip"), map[string]string{"dir/same.fb2": reviewFB2("Legacy book")})
	prev, err := st.ImportBook(ctx, store.IngestBook{BookPath: "collection.zip", Filename: "same.fb2", Format: "fb2", Title: "Legacy book"})
	if err != nil {
		t.Fatal(err)
	}
	assertBookSource(t, st, "Legacy book")
	result := reviewRun(t, st, Options{Roots: []string{root}, Workers: 1, Zip: true, Exts: []string{".fb2"}})
	if result.BooksUpdated != 1 || result.BooksCreated != 0 {
		t.Fatalf("legacy record was duplicated: %+v", result)
	}
	book, err := st.GetBook(ctx, prev.BookID)
	if err != nil || book.Filename != "dir/same.fb2" {
		t.Fatalf("lost legacy ID: %+v, %v", book, err)
	}
	assertBookSource(t, st, "Legacy book")

	row := strings.Join([]string{"Author:", "sf:", "Legacy book", "", "0", "same", "20",
		"same", "0", "fb2", "2020-01-01", "ru", "0", ""}, "\x04")
	reviewArchive(t, filepath.Join(root, "sample.inpx"), map[string]string{"collection.inp": row + "\n"})
	result = reviewRun(t, st, Options{Roots: []string{root}, Workers: 1, UseINPX: true})
	if result.BooksUpdated != 1 || result.BooksCreated != 0 {
		t.Fatalf("INPX created a second record for the nested entry: %+v", result)
	}
	assertBookSource(t, st, "Legacy book")
}

func TestAdditionalFormatsInExistingArchive(t *testing.T) {
	root := t.TempDir()
	reviewArchive(t, filepath.Join(root, "mixed.zip"), map[string]string{"one.fb2": reviewFB2("Existing FB2"), "Manual.pdf": "PDF fallback"})
	reviewFile(t, filepath.Join(root, "Notes.txt"), "Original text")
	reviewFile(t, filepath.Join(root, "empty.pdf"), "")
	st := newScanStore(t)
	opts := Options{Roots: []string{root}, Workers: 1, Zip: true, Exts: []string{".fb2"}}
	first := reviewRun(t, st, opts)
	if first.BooksCreated != 1 || first.ImportErrors != 0 {
		t.Fatalf("FB2 scan: %+v", first)
	}
	empty := 0
	opts.OnEmptyFile = func(path string) {
		if strings.HasSuffix(path, "empty.pdf") {
			empty++
		}
	}
	opts.Exts = nil // default all supported formats
	second := reviewRun(t, st, opts)
	if second.BooksCreated != 2 || second.BooksUpdated != 0 || second.ImportErrors != 0 {
		t.Fatalf("supplemental scan: %+v", second)
	}
	third := reviewRun(t, st, opts)
	if third.BooksCreated != 0 || third.BooksUpdated != 0 || third.Skipped != 3 || third.ImportErrors != 0 {
		t.Fatalf("repeat scan: %+v", third)
	}
	if empty != 1 {
		t.Fatalf("empty PDF logged %d times", empty)
	}
	opts.FullRescan = true
	full := reviewRun(t, st, opts)
	if full.BooksCreated != 0 || full.BooksUpdated != 3 || full.ImportErrors != 0 || empty != 2 {
		t.Fatalf("full scan: %+v, empty=%d", full, empty)
	}
	pg, err := st.SearchBooks(t.Context(), "Manual", 1, 20)
	if err != nil || len(pg.Items) != 1 || pg.Items[0].Title != "Manual" || pg.Items[0].Format != "pdf" {
		t.Fatalf("book: %+v %v", pg, err)
	}
	source, err := st.BookFile(t.Context(), pg.Items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Reader.Close()
	data, err := io.ReadAll(source.Reader)
	if err != nil || string(data) != "PDF fallback" || source.ContentType != "application/pdf" {
		t.Fatalf("original: %q %s %v", data, source.ContentType, err)
	}
}

func TestMixedScanINPXAndOtherFormats(t *testing.T) {
	root := t.TempDir()
	indexed, technical := filepath.Join(root, "Fiction"), filepath.Join(root, "Technical")
	for _, dir := range []string{indexed, technical} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	line := strings.Join([]string{"Author:", "sf:", "Excluded book", "", "0", "book", "20", "book", "1", "fb2", "2020-01-01", "ru", "0", ""}, "\x04")
	reviewArchive(t, filepath.Join(indexed, "index.inpx"), map[string]string{"books.inp": line + "\n"})
	reviewArchive(t, filepath.Join(indexed, "books.zip"), map[string]string{"book.fb2": reviewFB2("Excluded book"), "Manual.txt": "Technical manual"})
	reviewFile(t, filepath.Join(technical, "one.fb2"), reviewFB2("Outside index"))
	reviewFile(t, filepath.Join(technical, "radio.djvu"), "test book")
	st := newScanStore(t)
	res := reviewRun(t, st, Options{Roots: []string{root}, Workers: 1, Zip: true, UseINPX: true})
	if res.BooksCreated != 3 || res.ImportErrors != 0 {
		t.Fatalf("mixed scan: %+v", res)
	}
	pg, err := st.SearchBooks(t.Context(), "Excluded", 1, 20)
	if err != nil || pg.Total != 0 {
		t.Fatalf("excluded book was imported: %+v %v", pg, err)
	}
}
