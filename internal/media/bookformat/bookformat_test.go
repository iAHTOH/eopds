package bookformat

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func packageBytes(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, data := range files {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func coverPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 20, 30))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestEPUBMetadataAndCover(t *testing.T) {
	cover := coverPNG(t)
	raw := packageBytes(t, map[string][]byte{
		"META-INF/container.xml":   []byte(`<container><rootfiles><rootfile full-path="OPS/content.opf"/></rootfiles></container>`),
		"OPS/content.opf":          []byte(`<package xmlns:dc="http://purl.org/dc/elements/1.1/"><metadata><dc:title>Книга EPUB</dc:title><dc:creator>Автор Один</dc:creator><dc:creator>Автор Два</dc:creator><dc:language>ru</dc:language><dc:subject>sf</dc:subject><dc:description>&lt;p&gt;Аннотация&lt;/p&gt;</dc:description><dc:date>2025-01-02T00:00:00Z</dc:date><meta name="calibre:series" content="Серия"/><meta name="calibre:series_index" content="3"/></metadata><manifest><item id="cover" href="images/cover%20one.png" properties="cover-image"/></manifest></package>`),
		"OPS/images/cover one.png": cover,
	})
	m, err := ReadMetadata(t.Context(), "epub", bytes.NewReader(raw), int64(len(raw)))
	if err != nil || m.Title != "Книга EPUB" || len(m.Authors) != 2 || m.Lang != "ru" || m.Annotation != "Аннотация" || m.Series == nil || m.Series.Index != 3 || m.DocDate != "2025-01-02" || len(m.Genres) != 1 {
		t.Fatalf("metadata: %+v %v", m, err)
	}
	c, d, err := ExtractCover(t.Context(), "epub", bytes.NewReader(raw), int64(len(raw)), true)
	if err != nil || d == nil || d.Title != m.Title || c.ContentType != "image/png" || !bytes.Equal(c.Data, cover) {
		t.Fatalf("cover: %s %v", c.ContentType, err)
	}
}

func TestDOCXMetadataAndCover(t *testing.T) {
	cover := coverPNG(t)
	raw := packageBytes(t, map[string][]byte{"docProps/core.xml": []byte(`<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dcterms="http://purl.org/dc/terms/"><dc:title>Manual</dc:title><dc:creator>Writer</dc:creator><dc:description>Description</dc:description><dcterms:created>2024-01-01T10:00:00Z</dcterms:created></cp:coreProperties>`), "docProps/thumbnail.png": cover})
	c, m, err := ExtractCover(t.Context(), "docx", bytes.NewReader(raw), int64(len(raw)), true)
	if err != nil || m == nil || m.Title != "Manual" || len(m.Authors) != 1 || m.Authors[0] != "Writer" || m.DocDate != "2024-01-01" || !bytes.Equal(c.Data, cover) {
		t.Fatalf("DOCX: %+v %v", m, err)
	}
}

func samplePDF() []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	stream := "BT /F1 14 Tf 20 100 Td (Sample) Tj ET"
	objects := []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>", "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 300] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>", fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream), "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>", "<< /Title (PDF manual) /Author (Test Author) /Subject (Book summary) /CreationDate (D:20240102000000Z) >>"}
	var offsets []int
	for i, obj := range objects {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	start := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R /Info 6 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, start)
	return b.Bytes()
}

func needCommands(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("%s is not installed", name)
		}
	}
}

func TestPDFMetadataAndCover(t *testing.T) {
	needCommands(t, "pdfinfo", "pdftoppm")
	raw := samplePDF()
	c, m, err := ExtractCover(t.Context(), "pdf", bytes.NewReader(raw), int64(len(raw)), true)
	if err != nil || m == nil || m.Title != "PDF manual" || m.Annotation != "Book summary" || len(m.Authors) != 1 || m.Authors[0] != "Test Author" || m.DocDate != "2024-01-02" {
		t.Fatalf("PDF metadata: %+v %v", m, err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(c.Data))
	if err != nil || format != "jpeg" || cfg.Width != 400 || cfg.Height != 600 {
		t.Fatalf("PDF cover: %+v %s %v", cfg, format, err)
	}
}

func TestDjVuMetadataAndCover(t *testing.T) {
	needCommands(t, "c44", "djvused", "ddjvu")
	dir := t.TempDir()
	ppm, djvu, metadata := filepath.Join(dir, "page.ppm"), filepath.Join(dir, "book.djvu"), filepath.Join(dir, "metadata.txt")
	imageData := append([]byte("P6\n40 60\n255\n"), bytes.Repeat([]byte{80, 100, 120}, 40*60)...)
	if err := os.WriteFile(ppm, imageData, 0600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("c44", ppm, djvu).CombinedOutput(); err != nil {
		t.Fatalf("c44: %s %v", output, err)
	}
	if err := os.WriteFile(metadata, []byte("title\t\"Radio magazine\"\nauthor\t\"Editor\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("djvused", "-s", "-e", "select 1; set-meta "+metadata, djvu).CombinedOutput(); err != nil {
		t.Fatalf("djvused: %s %v", output, err)
	}
	f, err := os.Open(djvu)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, _ := f.Stat()
	c, m, err := ExtractCover(t.Context(), "djvu", f, info.Size(), true)
	if err != nil || m == nil || m.Title != "Radio magazine" || len(m.Authors) != 1 || m.Authors[0] != "Editor" {
		t.Fatalf("DjVu metadata: %+v %v", m, err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(c.Data))
	if err != nil || format != "jpeg" || cfg.Width > 400 || cfg.Height > 600 {
		t.Fatalf("DjVu cover: %+v %s %v", cfg, format, err)
	}
	if pages, err := DjVuPageCount(t.Context(), f, info.Size()); err != nil || pages != 1 {
		t.Fatalf("DjVu pages: %d %v", pages, err)
	}
	raw, err := os.ReadFile(djvu)
	if err != nil {
		t.Fatal(err)
	}
	data, err := DjVuPage(t.Context(), bytes.NewReader(raw), info.Size(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if cfg, typ, err := image.DecodeConfig(bytes.NewReader(data)); err != nil || typ != "jpeg" || cfg.Width > 1600 || cfg.Height > 2400 {
		t.Fatalf("DjVu page: %+v %s %v", cfg, typ, err)
	}
}
