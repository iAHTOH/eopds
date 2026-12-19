package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/service/scanning/scansvc"
	"github.com/iAHTOH/eopds/internal/store"
)

func TestLibraryINPXLazyMetadataSurvivesRescan(t *testing.T) {
	const title = "Книга из INPX"
	const annotation = "Аннотация из FB2."
	ctx := context.Background()
	root := t.TempDir()
	configDir := t.TempDir()
	cfg := config.Config{
		DBType: config.DBSQLite, DBPath: filepath.Join(configDir, "test.db"),
		RootLib: root, ConfigDir: configDir,
	}
	st, err := store.Open(ctx, cfg, nopMigrationLogger{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.CreateRootAdmin(ctx, "root", "unused", ""); err != nil {
		t.Fatal(err)
	}
	srv, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	srv.SetStore(st)

	var cover bytes.Buffer
	if err := jpeg.Encode(&cover, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	libraryArchive := filepath.Join(root, "sample.zip")
	fb2 := `<?xml version="1.0"?><FictionBook xmlns:l="http://www.w3.org/1999/xlink">
<description><title-info><book-title>` + title + `</book-title>
<annotation><p>` + annotation + `</p></annotation>
<coverpage><image l:href="#cover"/></coverpage></title-info></description>
<binary id="cover" content-type="image/jpeg">` + base64.StdEncoding.EncodeToString(cover.Bytes()) + `</binary>
</FictionBook>`
	writeLibraryTestArchive(t, libraryArchive, "book.fb2", fb2)
	row := strings.Join([]string{"Тест,Автор:", "sf:", title, "", "0", "book", "1000",
		"book", "0", "fb2", "2024-01-01", "ru", "0", ""}, "\x04")
	writeLibraryTestArchive(t, filepath.Join(root, "sample.inpx"), "sample.inp", row+"\n")

	opts := scansvc.Options{Roots: []string{root}, UseINPX: true}
	if result, err := scansvc.Run(ctx, st, opts); err != nil || result.BooksCreated != 1 {
		t.Fatalf("первый импорт: %+v, %v", result, err)
	}
	id := onlyBookID(t, st)
	before, err := st.GetBook(ctx, id)
	if err != nil || before.Annotation != "" || before.AnnotationLoaded {
		t.Fatalf("до открытия карточки: %+v, %v", before, err)
	}

	cardURL := fmt.Sprintf("/library/book/%d", id)
	firstCard := do(t, srv, http.MethodGet, cardURL, nil, nil)
	if firstCard.Code != http.StatusOK || !strings.Contains(firstCard.Body.String(), annotation) {
		t.Fatalf("аннотация не появилась при первом открытии карточки, HTTP %d", firstCard.Code)
	}
	coverCache := filepath.Join(configDir, "covers", fmt.Sprintf("%d.jpg", id))
	if _, err := os.Stat(coverCache); !os.IsNotExist(err) {
		t.Fatalf("обложка появилась до запроса изображения: %v", err)
	}
	coverURL := cardURL + "/cover"
	assertCover := func() {
		t.Helper()
		got := do(t, srv, http.MethodGet, coverURL, nil, nil)
		if got.Code != http.StatusOK || got.Header().Get("Content-Type") != "image/jpeg" ||
			!bytes.Equal(got.Body.Bytes(), cover.Bytes()) {
			t.Fatalf("обложка: HTTP %d, Content-Type %q, длина %d",
				got.Code, got.Header().Get("Content-Type"), got.Body.Len())
		}
	}
	assertCover()
	if cached, err := os.ReadFile(coverCache); err != nil || !bytes.Equal(cached, cover.Bytes()) {
		t.Fatalf("обложка не сохранилась в кэше: %v", err)
	}

	if result, err := scansvc.Run(ctx, st, opts); err != nil || result.BooksUpdated != 1 {
		t.Fatalf("повторный импорт: %+v, %v", result, err)
	}
	after, err := st.GetBook(ctx, id)
	if err != nil || after.Annotation != annotation || !after.AnnotationLoaded {
		t.Fatalf("после повторного импорта: %+v, %v", after, err)
	}
	if err := os.Remove(libraryArchive); err != nil {
		t.Fatal(err)
	}
	assertCover()
	cachedCard := do(t, srv, http.MethodGet, cardURL, nil, nil)
	if cachedCard.Code != http.StatusOK || !strings.Contains(cachedCard.Body.String(), annotation) {
		t.Fatalf("аннотация недоступна из БД без исходного архива, HTTP %d", cachedCard.Code)
	}
}

func writeLibraryTestArchive(t *testing.T, path, entry, content string) {
	t.Helper()
	var data bytes.Buffer
	archive := zip.NewWriter(&data)
	w, err := archive.Create(entry)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, content); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}
