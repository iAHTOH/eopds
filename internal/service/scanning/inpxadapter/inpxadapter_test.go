package inpxadapter

import (
	"testing"

	"github.com/iAHTOH/eopds/internal/service/scanning/inpx"
	"github.com/iAHTOH/eopds/internal/service/scanning/walk"
)

func TestAdaptBuildsPathsAndRating(t *testing.T) {
	e := inpx.Entry{
		Authors: []string{"Громов,Александр,Николаевич"},
		Genres:  []string{"sf_social"},
		Title:   "Первый из могикан",
		Series:  "Мир матриархата",
		SeqNo:   2,
		File:    "110119",
		Size:    1230745,
		LibID:   "110119",
		Ext:     "fb2",
		Date:    "2008-07-05",
		Lang:    "ru",
		LibRate: 3,
	}
	b := Adapt(e, "fb2.Flibusta.Net", "flibusta_fb2_local.inpx", "fb2")

	if b.RelPath != "fb2.Flibusta.Net" {
		t.Fatalf("RelPath: %q", b.RelPath)
	}
	if b.ArchivePath != "fb2.Flibusta.Net/flibusta_fb2_local.inpx" {
		t.Fatalf("ArchivePath: %q", b.ArchivePath)
	}
	// Без Archive (нет имени .inp) остаётся запасной путь по FILE.
	if b.BookPath != "fb2.Flibusta.Net/fb2/110119.zip" {
		t.Fatalf("BookPath: %q", b.BookPath)
	}
	if b.Filename != "110119.fb2" || b.Format != "fb2" {
		t.Fatalf("filename/format: %q/%q", b.Filename, b.Format)
	}
	// LIBRATE 3 -> 6 в шкале 0..10.
	if b.LibRate != 6 {
		t.Fatalf("LibRate: %d", b.LibRate)
	}
	if b.SeriesTitle != "Мир матриархата" || b.SeriesIndex != 2 {
		t.Fatalf("series: %q/%d", b.SeriesTitle, b.SeriesIndex)
	}
}

func TestAdaptRecordCarriesCatalogTypeAndRating(t *testing.T) {
	e := inpx.Entry{File: "x", LibID: "x", Ext: "fb2", Title: "T", LibRate: 5}
	b := Adapt(e, "", "lib.inpx", "")
	rec := b.Record()
	if rec.Kind != "book" {
		t.Fatalf("kind: %q", rec.Kind)
	}
	if rec.CatalogType != walk.CatINPX {
		t.Fatalf("catalog type: %d", rec.CatalogType)
	}
	if rec.LibRate != 10 {
		t.Fatalf("lib rate in record: %d", rec.LibRate)
	}
	if rec.Filename != "x.fb2" {
		t.Fatalf("filename: %q", rec.Filename)
	}
	if rec.BookPath != "x.zip" {
		t.Fatalf("book path: %q", rec.BookPath)
	}
}

func TestAdaptEmptyTitleFallsBackToFilename(t *testing.T) {
	e := inpx.Entry{File: "42", LibID: "42", Ext: "fb2"}
	b := Adapt(e, "a", "b.inpx", "fb2")
	if b.Title != "42.fb2" {
		t.Fatalf("title: %q", b.Title)
	}
}

func TestJoinRel(t *testing.T) {
	cases := []struct {
		parts []string
		want  string
	}{
		{[]string{"a", "b", "c.zip"}, "a/b/c.zip"},
		{[]string{"", "a", ".", "b"}, "a/b"},
		{[]string{"/a/", "b"}, "a/b"},
	}
	for _, c := range cases {
		if got := joinRel(c.parts...); got != c.want {
			t.Errorf("joinRel(%v)=%q, want %q", c.parts, got, c.want)
		}
	}
}

// TestAdaptArchiveFromInpName — путь к ZIP строится по имени .inp-файла,
// а не по LIBID/FILE.
//
// Регрессия: раньше BookPath собирался из LIBID (195279.zip), хотя ZIP в
// библиотеке Flibusta называются по .inp (d.fb2-009373-367300.zip). В итоге
// все 599 432 книги после INPX-скана указывали на несуществующий файл:
// не скачивались ни книги, ни обложки.
func TestAdaptArchiveFromInpName(t *testing.T) {
	e := inpx.Entry{
		Title:   "Книга",
		File:    "110119",
		LibID:   "110119",
		Ext:     "fb2",
		Archive: "d.fb2-009373-367300",
	}
	b := Adapt(e, "fb2.Flibusta.Net", "flibusta_fb2_local.inpx", "fb2")
	if b.BookPath != "fb2.Flibusta.Net/fb2/d.fb2-009373-367300.zip" {
		t.Fatalf("BookPath = %q, ожидался архив по имени .inp", b.BookPath)
	}
	if b.Filename != "110119.fb2" {
		t.Fatalf("Filename = %q, имя файла внутри архива не должно меняться", b.Filename)
	}
}

// TestAdaptArchiveAlreadyZip — если имя архива уже с .zip, второй не добавляем.
func TestAdaptArchiveAlreadyZip(t *testing.T) {
	e := inpx.Entry{File: "1", LibID: "1", Ext: "fb2", Archive: "a.zip"}
	b := Adapt(e, "", "x.inpx", "")
	if b.BookPath != "a.zip" {
		t.Fatalf("BookPath = %q, want a.zip", b.BookPath)
	}
}
