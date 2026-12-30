package store

import (
	"slices"
	"testing"
)

// Именованные закладки не должны подменять сохранённый прогресс чтения.
func TestBookmarksDoNotAffectReadingProgress(t *testing.T) {
	st := newTestStore(t)
	ctx := t.Context()
	uid, err := st.CreateRootAdmin(ctx, "u1", "hash", "")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	b1 := importBook(t, st, "/lib/a", "Альфа")
	b2 := importBook(t, st, "/lib/b", "Бета")
	if err := st.AddToShelf(ctx, uid, b1); err != nil {
		t.Fatalf("add to shelf: %v", err)
	}
	if err := st.SaveReadingProgress(ctx, uid, b1, "percent:40.00"); err != nil {
		t.Fatalf("save progress: %v", err)
	}
	bmID, err := st.AddBookmark(ctx, uid, b1, "percent:15.00", "Первая закладка")
	if err != nil {
		t.Fatalf("add bookmark: %v", err)
	}

	if pos, err := st.ReadingProgress(ctx, uid, b1); err != nil || pos != "percent:40.00" {
		t.Fatalf("прогресс после именной закладки: %q, %v", pos, err)
	}
	states, err := st.UserBookStates(ctx, uid, []int64{b1, b2})
	if err != nil {
		t.Fatalf("user book states: %v", err)
	}
	got := states[b1]
	if !got.OnShelf || got.ReadPosition != "percent:40.00" || got.ReadPercent != 40 {
		t.Fatalf("состояние книги b1: %+v", got)
	}
	if states[b2].OnShelf || states[b2].ReadPosition != "" || states[b2].ReadPercent != 0 {
		t.Fatalf("состояние книги b2: %+v", states[b2])
	}

	cont, err := st.ContinueReading(ctx, uid, 5)
	if err != nil {
		t.Fatalf("continue reading: %v", err)
	}
	if len(cont) != 1 || cont[0].ID != b1 || cont[0].ReadPercent != 40 {
		t.Fatalf("продолжение чтения: %+v", cont)
	}

	list, err := st.ListBookmarks(ctx, uid, b1)
	if err != nil || len(list) != 1 || list[0].ID != bmID || list[0].Note != "Первая закладка" {
		t.Fatalf("список закладок: %+v, %v", list, err)
	}
	if err := st.DeleteBookmark(ctx, uid, b1, bmID); err != nil {
		t.Fatalf("delete bookmark: %v", err)
	}
	if pos, err := st.ReadingProgress(ctx, uid, b1); err != nil || pos != "percent:40.00" {
		t.Fatalf("прогресс после удаления закладки: %q, %v", pos, err)
	}

	// Дочитанная книга не попадает в «Продолжить чтение».
	if err := st.AddToShelf(ctx, uid, b2); err != nil {
		t.Fatalf("add second book to shelf: %v", err)
	}
	if err := st.SaveReadingProgress(ctx, uid, b2, "percent:100.00"); err != nil {
		t.Fatalf("save finished progress: %v", err)
	}
	cont, err = st.ContinueReading(ctx, uid, 5)
	if err != nil || len(cont) != 1 || cont[0].ID != b1 {
		t.Fatalf("продолжение чтения с дочитанной книгой: %+v, %v", cont, err)
	}
}

func TestBookListAnyContainsAndSort(t *testing.T) {
	st := newTestStore(t)
	ctx := t.Context()
	uid, err := st.CreateRootAdmin(ctx, "u1", "hash", "")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	type spec struct {
		title, author, series string
	}
	ids := make([]int64, 0, 3)
	for i, s := range []spec{
		{"Альфа", "Иванов", "Сага"},
		{"Бета", "Петров", ""},
		{"Гамма", "Иванов", ""},
	} {
		res, err := st.ImportBook(ctx, IngestBook{
			RelPath: ".", Filename: s.title + ".fb2", Format: "fb2",
			Title: s.title, Authors: []string{s.author}, SeriesTitle: s.series,
		})
		if err != nil {
			t.Fatalf("import %d: %v", i, err)
		}
		ids = append(ids, res.BookID)
	}
	// Разные оценки, чтобы проверить сортировку по рейтингу.
	if err := st.SetBookRating(ctx, ids[1], uid, 10); err != nil {
		t.Fatal(err)
	}
	if err := st.SetBookRating(ctx, ids[2], uid, 8); err != nil {
		t.Fatal(err)
	}

	titles := func(filter BooksFilter) []string {
		t.Helper()
		pg, err := st.ListBooks(ctx, filter, 1, 10)
		if err != nil {
			t.Fatalf("list books: %v", err)
		}
		out := make([]string, 0, len(pg.Items))
		for _, b := range pg.Items {
			out = append(out, b.Title)
		}
		return out
	}

	if got := titles(BooksFilter{AnyContains: "иванов"}); !slices.Equal(got, []string{"Альфа", "Гамма"}) {
		t.Errorf("поиск по автору: %v", got)
	}
	if got := titles(BooksFilter{AnyContains: "сага"}); !slices.Equal(got, []string{"Альфа"}) {
		t.Errorf("поиск по серии: %v", got)
	}
	if got := titles(BooksFilter{AnyContains: "бета"}); !slices.Equal(got, []string{"Бета"}) {
		t.Errorf("поиск по названию: %v", got)
	}
	if got := titles(BooksFilter{Sort: "title"}); !slices.Equal(got, []string{"Альфа", "Бета", "Гамма"}) {
		t.Errorf("сортировка по названию: %v", got)
	}
	if got := titles(BooksFilter{Sort: "date"}); !slices.Equal(got, []string{"Гамма", "Бета", "Альфа"}) {
		t.Errorf("сортировка по дате: %v", got)
	}
	if got := titles(BooksFilter{Sort: "rating"}); !slices.Equal(got, []string{"Бета", "Гамма", "Альфа"}) {
		t.Errorf("сортировка по рейтингу: %v", got)
	}
	pg, err := st.ListBooks(ctx, BooksFilter{Sort: "rating"}, 1, 10)
	if err != nil {
		t.Fatalf("list books for ratings: %v", err)
	}
	if pg.Items[0].RatingAvg != 5 || pg.Items[0].RatingCount != 1 {
		t.Errorf("рейтинг книги Бета: %+v", pg.Items[0])
	}
}
