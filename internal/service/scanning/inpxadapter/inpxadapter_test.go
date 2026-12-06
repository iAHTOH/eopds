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
