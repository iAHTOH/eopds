package store

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestBookThumbnailKeepsOriginalAndClearsWithCache(t *testing.T) {
	st := newTestStore(t).(*DBStore)
	st.cacheDir = t.TempDir()
	book, err := st.ImportBook(t.Context(), IngestBook{RelPath: ".", Filename: "test.fb2", Format: "fb2", Title: "Test"})
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 600, 900))
	for y := 0; y < 900; y++ {
		for x := 0; x < 600; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 100, A: 255})
		}
	}
	var original bytes.Buffer
	if err := png.Encode(&original, img); err != nil {
		t.Fatal(err)
	}
	st.writeCoverCache(book.BookID, Cover{ContentType: "image/png", Data: original.Bytes()})
	thumb, err := st.BookThumbnail(t.Context(), book.BookID)
	if err != nil || thumb.ContentType != "image/webp" {
		t.Fatalf("thumbnail: %s, %v", thumb.ContentType, err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(thumb.Data))
	if err != nil || format != "webp" || cfg.Width != 200 || cfg.Height != 300 {
		t.Fatalf("thumbnail dimensions: %+v %s %v", cfg, format, err)
	}
	cached, err := st.BookThumbnail(t.Context(), book.BookID)
	if err != nil || !bytes.Equal(cached.Data, thumb.Data) {
		t.Fatal("thumbnail cache did not return the same image")
	}
	full, err := st.BookCover(t.Context(), book.BookID)
	if err != nil || !bytes.Equal(full.Data, original.Bytes()) {
		t.Fatal("original cover was changed")
	}
	if _, err := st.ClearCachedMetadata(nil); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Clean(st.cacheDir))
	if err != nil || len(entries) != 0 {
		t.Fatalf("cover cache was not cleared: %+v, %v", entries, err)
	}
}
