package inpx

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// buildLine собирает строку индекса из полей через 0x04.
func buildLine(fields ...string) string {
	return strings.Join(fields, string(rune(fieldSep))) + "\r\n"
}

func makeINPX(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "test.inpx")
	f, err := os.Create(p)
	if err != nil {
		t.Fatalf("create inpx: %v", err)
	}
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, werr := zw.Create(name)
		if werr != nil {
			t.Fatalf("zip create %s: %v", name, werr)
		}
		if _, werr := io.WriteString(w, body); werr != nil {
			t.Fatalf("zip write %s: %v", name, werr)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("file close: %v", err)
	}
	return p
}

func TestParseEntryDefaultStructure(t *testing.T) {
	line := buildLine(
		"Громов,Александр,Николаевич:",
		"sf_social:",
		"Первый из могикан",
		"Мир матриархата",
		"2",
		"110119",
		"1230745",
		"110119",
		"0",
		"fb2",
		"2008-07-05",
		"ru",
		"3",
		"",
	)
	e, err := ParseEntry([]byte(strings.TrimRight(line, "\r\n")), DefaultStructure())
	if err != nil {
		t.Fatalf("ParseEntry: %v", err)
	}
	if len(e.Authors) != 1 || e.Authors[0] != "Громов,Александр,Николаевич" {
		t.Fatalf("authors: %#v", e.Authors)
	}
	if len(e.Genres) != 1 || e.Genres[0] != "sf_social" {
		t.Fatalf("genres: %#v", e.Genres)
	}
	if e.Title != "Первый из могикан" {
		t.Fatalf("title: %q", e.Title)
	}
	if e.Series != "Мир матриархата" || e.SeqNo != 2 {
		t.Fatalf("series: %q/%d", e.Series, e.SeqNo)
	}
	if e.File != "110119" || e.Size != 1230745 || e.LibID != "110119" {
		t.Fatalf("file: %+v", e)
	}
	if e.Deleted || e.Ext != "fb2" || e.Date != "2008-07-05" || e.Lang != "ru" {
		t.Fatalf("misc: %+v", e)
	}
	if e.LibRate != 3 {
		t.Fatalf("librate: %d", e.LibRate)
	}
}

func TestParseEntryMultipleValues(t *testing.T) {
	line := buildLine(
		"Иванов,Иван:Петров,Пётр:",
		"sf:det:",
		"Книга", "", "", "abc", "0", "", "0", "fb2", "", "ru", "5", "key",
	)
	e, err := ParseEntry([]byte(strings.TrimRight(line, "\r\n")), DefaultStructure())
	if err != nil {
		t.Fatalf("ParseEntry: %v", err)
	}
	if len(e.Authors) != 2 || len(e.Genres) != 2 {
		t.Fatalf("multi: authors=%v genres=%v", e.Authors, e.Genres)
	}
	if e.Size != 0 {
		t.Fatalf("size: %d", e.Size)
	}
	if e.LibRate != 5 {
		t.Fatalf("librate: %d", e.LibRate)
	}
}

func TestParseEntryCustomStructure(t *testing.T) {
	st := NewStructure([]string{"TITLE", "AUTHOR", "LIBRATE", "EXT"})
	line := buildLine("Заголовок", "Автор:", "4", "pdf")
	e, err := ParseEntry([]byte(strings.TrimRight(line, "\r\n")), st)
	if err != nil {
		t.Fatalf("ParseEntry: %v", err)
	}
	if e.Title != "Заголовок" || e.Authors[0] != "Автор" || e.LibRate != 4 || e.Ext != "pdf" {
		t.Fatalf("custom: %+v", e)
	}
}

func TestParseEntryShortLine(t *testing.T) {
	// Строка короче структуры — не падаем, недостающие поля пустые.
	e, err := ParseEntry([]byte("Автор"), DefaultStructure())
	if err != nil {
		t.Fatalf("ParseEntry: %v", err)
	}
	if len(e.Authors) != 1 || e.Title != "" {
		t.Fatalf("short: %+v", e)
	}
}

func TestParseSizeAndSeqNo(t *testing.T) {
	cases := []struct {
		in   string
		seq  int
		size int64
	}{
		{"", 0, 0},
		{"abc", 0, 0},
		{"1.5", 1, 0},
		{"2", 2, 2},
	}
	for _, c := range cases {
		if got := parseSeqNo(c.in); got != c.seq {
			t.Errorf("parseSeqNo(%q)=%d, want %d", c.in, got, c.seq)
		}
		if got := parseSize(c.in); got != c.size {
			t.Errorf("parseSize(%q)=%d, want %d", c.in, got, c.size)
		}
	}
	if got := parseSize("1024"); got != 1024 {
		t.Errorf("parseSize(1024)=%d", got)
	}
}

func TestParseLibRateRange(t *testing.T) {
	cases := map[string]int{"": 0, "0": 0, "1": 1, "5": 5, "6": 0, "-1": 0, "4.7": 4}
	for in, want := range cases {
		if got := parseLibRate(in); got != want {
			t.Errorf("parseLibRate(%q)=%d, want %d", in, got, want)
		}
	}
}

func TestReaderReadsAllFiles(t *testing.T) {
	l1 := buildLine("A1:", "sf:", "Книга 1", "", "", "1", "10", "1", "0", "fb2", "", "ru", "2", "")
	l2 := buildLine("A2:", "det:", "Книга 2", "", "", "2", "20", "2", "0", "fb2", "", "ru", "4", "")
	p := makeINPX(t, map[string]string{
		"a.inp": l1,
		"b.inp": l2,
	})
	r, err := Open(p)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer r.Close()

	var titles []string
	for {
		e, nerr := r.Next()
		if nerr == io.EOF {
			break
		}
		if nerr != nil {
			t.Fatalf("Next: %v", nerr)
		}
		titles = append(titles, e.Title)
	}
	if len(titles) != 2 {
		t.Fatalf("titles: %v", titles)
	}
}

func TestReaderHonoursStructureInfo(t *testing.T) {
	// structure.info меняет порядок: сначала TITLE.
	line := buildLine("Заголовок", "Автор1:", "5", "fb2")
	p := makeINPX(t, map[string]string{
		"structure.info": "TITLE\nAUTHOR\nLIBRATE\nEXT\n",
		"x.inp":          line,
	})
	r, err := Open(p)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer r.Close()
	e, err := r.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if e.Title != "Заголовок" || e.LibRate != 5 || e.Ext != "fb2" {
		t.Fatalf("entry: %+v", e)
	}
}

func TestReaderSkipsBlankLines(t *testing.T) {
	body := "\r\n" + buildLine("A:", "sf:", "K", "", "", "1", "1", "1", "0", "fb2", "", "ru", "0", "") + "\r\n"
	p := makeINPX(t, map[string]string{"z.inp": body})
	r, err := Open(p)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer r.Close()
	n := 0
	for {
		_, nerr := r.Next()
		if nerr == io.EOF {
			break
		}
		if nerr != nil {
			t.Fatalf("Next: %v", nerr)
		}
		n++
	}
	if n != 1 {
		t.Fatalf("read %d entries, want 1", n)
	}
}

func TestParseStructureTooLarge(t *testing.T) {
	_, err := ParseStructure(strings.NewReader(strings.Repeat("A", maxStructureInfoSize+1)))
	if !errors.Is(err, ErrStructureTooLarge) {
		t.Fatalf("ожидалась ErrStructureTooLarge, получено %v", err)
	}
}

func TestOpenRejectsOversizedStructureInfo(t *testing.T) {
	p := makeINPX(t, map[string]string{
		"structure.info": strings.Repeat("A", maxStructureInfoSize+1),
	})
	if _, err := Open(p); !errors.Is(err, ErrStructureTooLarge) {
		t.Fatalf("ожидалась ErrStructureTooLarge, получено %v", err)
	}
}

func TestReaderRejectsTooLongLine(t *testing.T) {
	p := makeINPX(t, map[string]string{
		"a.inp": strings.Repeat("A", maxInpLineSize+1),
	})
	r, err := Open(p)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer r.Close()
	if _, err := r.Next(); !errors.Is(err, ErrLineTooLong) {
		t.Fatalf("ожидалась ErrLineTooLong, получено %v", err)
	}
}

func TestReaderNextContextCanceled(t *testing.T) {
	p := makeINPX(t, map[string]string{
		"a.inp": buildLine("A:", "sf:", "K", "", "", "1", "1", "1", "0", "fb2", "", "ru", "0", ""),
	})
	r, err := Open(p)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer r.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.NextContext(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("ожидалась context.Canceled, получено %v", err)
	}
}

func TestReadFileWithBOM(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "one.inp")
	body := "\ufeff" + buildLine("A:", "sf:", "K", "", "", "1", "1", "1", "0", "fb2", "", "ru", "0", "")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := ReadFile(p, func(e Entry) error {
		got = append(got, e.Title)
		return nil
	}); err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if len(got) != 1 || got[0] != "K" {
		t.Fatalf("entries: %v", got)
	}
}
