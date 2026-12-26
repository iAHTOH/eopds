package store

import (
	"context"
	"testing"
)

// Рейтинг INPX влияет на среднее, но не увеличивает число читательских голосов.
func TestLibraryRatingImported(t *testing.T) {
	st := newTestStore(t).(*DBStore)
	ctx := context.Background()

	// Книга с рейтингом библиотеки 6 (INPX LIBRATE 3 -> 6).
	res, err := st.ImportBook(ctx, IngestBook{
		RelPath:  "/lib/inpx",
		BookPath: "/lib/inpx/fb2/1.zip",
		Filename: "1.fb2",
		Format:   "fb2",
		Title:    "Книга с рейтингом",
		LibRate:  6,
	})
	if err != nil {
		t.Fatalf("import: %v", err)
	}

	libID, err := st.EnsureLibraryUser(ctx)
	if err != nil {
		t.Fatalf("ensure library user: %v", err)
	}
	if libID <= 0 {
		t.Fatalf("library id: %d", libID)
	}

	// Оценка записана одной строкой от служебного пользователя.
	var score int
	q := "SELECT score FROM book_ratings WHERE book_id = ? AND user_id = ?"
	if err := st.db.QueryRowContext(ctx, q, res.BookID, libID).Scan(&score); err != nil {
		t.Fatalf("library rating row: %v", err)
	}
	if score != 6 {
		t.Fatalf("library score = %d, want 6", score)
	}

	// Пользователь портала ставит свою оценку: 10.
	uid, err := st.CreateUser(ctx, "reader1", "r@example.com", "hash", "reader")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := st.SetBookRating(ctx, res.BookID, uid, 10); err != nil {
		t.Fatalf("set rating: %v", err)
	}

	// Среднее = (6+10)/2 / 2 = 4 звезды.
	sum, err := st.BookRatingSummary(ctx, res.BookID, uid)
	if err != nil {
		t.Fatalf("summary: %v", err)
	}
	if sum.Avg != 4 {
		t.Fatalf("avg stars = %v, want 4", sum.Avg)
	}
	if sum.MyScore != 10 {
		t.Fatalf("my score = %d, want 10", sum.MyScore)
	}

	// Список пользователей скрывает служебную учётку.
	users, err := st.ListUsers(ctx)
	if err != nil {
		t.Fatalf("list users: %v", err)
	}
	for _, u := range users {
		if u.Username == "library" {
			t.Fatalf("library user must be hidden in ListUsers")
		}
	}
	if len(users) != 1 {
		t.Fatalf("users = %d, want 1", len(users))
	}
}

// Повторный импорт с другой оценкой обновляет строку (ветка ON CONFLICT),
// а не передаёт SQL-выражение времени как строковый параметр.
func TestLibraryRatingUpdatedOnConflict(t *testing.T) {
	st := newTestStore(t).(*DBStore)
	ctx := context.Background()

	base := IngestBook{
		RelPath:  "/lib/x",
		BookPath: "/lib/x/1.zip",
		Filename: "1.fb2",
		Format:   "fb2",
		Title:    "K",
		LibRate:  4,
	}
	res, err := st.ImportBook(ctx, base)
	if err != nil {
		t.Fatalf("import #1: %v", err)
	}
	base.LibRate = 8
	if _, err := st.ImportBook(ctx, base); err != nil {
		t.Fatalf("import #2: %v", err)
	}

	libID, err := st.EnsureLibraryUser(ctx)
	if err != nil {
		t.Fatalf("ensure library user: %v", err)
	}
	var score int
	var updatedAt string
	q := "SELECT score, updated_at FROM book_ratings WHERE book_id = ? AND user_id = ?"
	if err := st.db.QueryRowContext(ctx, q, res.BookID, libID).Scan(&score, &updatedAt); err != nil {
		t.Fatalf("library rating row: %v", err)
	}
	if score != 8 {
		t.Fatalf("library score = %d, want 8", score)
	}
	if updatedAt == "" || updatedAt == "CURRENT_TIMESTAMP" {
		t.Fatalf("updated_at = %q, ожидалось вычисленное значение времени", updatedAt)
	}
}

func TestLibraryRatingClearedWhenZero(t *testing.T) {
	st := newTestStore(t).(*DBStore)
	ctx := context.Background()

	base := IngestBook{
		RelPath:  "/lib/x",
		BookPath: "/lib/x/1.zip",
		Filename: "1.fb2",
		Format:   "fb2",
		Title:    "K",
		LibRate:  8,
	}
	if _, err := st.ImportBook(ctx, base); err != nil {
		t.Fatalf("import #1: %v", err)
	}
	base.LibRate = 0
	if _, err := st.ImportBook(ctx, base); err != nil {
		t.Fatalf("import #2: %v", err)
	}

	var cnt int
	if err := st.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM book_ratings").Scan(&cnt); err != nil {
		t.Fatalf("count: %v", err)
	}
	if cnt != 0 {
		t.Fatalf("book_ratings rows = %d, want 0", cnt)
	}
}
