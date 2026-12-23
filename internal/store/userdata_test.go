package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/platform/config"
)

// newUserDataTestStore открывает пустую базу для проверки копии: SQLite по
// умолчанию, а при заданном EOPDS_TEST_POSTGRES_DSN — PostgreSQL.
func newUserDataTestStore(t *testing.T) (*DBStore, string) {
	t.Helper()
	root := t.TempDir()
	if dsn := os.Getenv("EOPDS_TEST_POSTGRES_DSN"); dsn != "" {
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		cfg := config.Config{DBType: config.DBPostgres, RootLib: root}
		cfg.DBHost, cfg.DBPort, cfg.DBName, cfg.DBUser, cfg.DBPassword = pgParts(dsn)
		st, err := Open(context.Background(), cfg, nopLogger{})
		if err != nil {
			t.Fatalf("open postgres store: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		s := st.(*DBStore)
		// База могла остаться от прошлого прогона: начинаем с нуля.
		if err := s.wipeAll(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := applyMigrations(context.Background(), s.db, s.kind, nil); err != nil {
			t.Fatal(err)
		}
		return s, root
	}
	st, root2 := newTestStoreWithRoot(t)
	return st.(*DBStore), root2
}

// pgParts разбирает DSN вида postgres://user:pass@host:port/db.
func pgParts(dsn string) (host string, port int, name, user, pass string) {
	u, err := url.Parse(dsn)
	if err != nil {
		return "", 0, "", "", ""
	}
	port, _ = strconv.Atoi(u.Port())
	if port == 0 {
		port = 5432
	}
	pw, _ := u.User.Password()
	return u.Hostname(), port, strings.TrimPrefix(u.Path, "/"), u.User.Username(), pw
}

// Копия пользовательских данных: экспорт, снос базы, восстановление.
// Книги едут скелетами, все ссылки на них переживают смену book_id.
func TestUserDataDumpRestore(t *testing.T) {
	ctx := context.Background()
	s, root := newUserDataTestStore(t)
	st := Store(s)

	touchBook(t, root, "a", "one.fb2")
	touchBook(t, root, "b", "two.fb2")
	r1, err := st.ImportBook(ctx, keyedBook("a", "one.fb2", "k1:aaa"))
	if err != nil {
		t.Fatal(err)
	}
	r2, err := st.ImportBook(ctx, keyedBook("b", "two.fb2", "k2:bbb"))
	if err != nil {
		t.Fatal(err)
	}

	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := ex(s, ctx, q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	// Пользователи и всё, что они внесли.
	exec(`INSERT INTO users (id, username, email, password_hash, role, is_root, is_active) VALUES (7, 'anna', 'a@example.com', 'hash-a', 'reader', FALSE, TRUE)`)
	exec(`INSERT INTO users (id, username, email, password_hash, role, is_root, is_active, read_voice) VALUES (9, 'boris', 'b@example.com', 'hash-b', 'admin', TRUE, TRUE, 'ermil')`)
	exec(`INSERT INTO settings (key, value, updated_by_id) VALUES ('site.title', 'Моя библиотека', 9)`)
	exec(`INSERT INTO bookshelf (user_id, book_id) VALUES (7, ?)`, r1.BookID)
	exec(`INSERT INTO bookmarks (id, user_id, book_id, position, note) VALUES (3, 7, ?, '0.42', 'заметка')`, r2.BookID)
	exec(`INSERT INTO book_ratings (book_id, user_id, score) VALUES (?, 7, 5)`, r1.BookID)
	exec(`INSERT INTO book_comments (id, book_id, user_id, body) VALUES (4, ?, 9, 'отзыв')`, r2.BookID)
	exec(`INSERT INTO downloads (id, book_id, user_id, format) VALUES (5, ?, 7, 'fb2')`, r1.BookID)
	exec(`INSERT INTO user_subscriptions (user_id, kind) VALUES (7, 'new_books')`)
	exec(`INSERT INTO dm_conversations (id, kind) VALUES (11, 'direct')`)
	exec(`INSERT INTO dm_participants (conversation_id, user_id) VALUES (11, 7), (11, 9)`)
	exec(`INSERT INTO dm_messages (id, conversation_id, sender_id, body) VALUES (12, 11, 7, 'привет')`)
	exec(`INSERT INTO dm_notifications (id, user_id, conversation_id, due_at) VALUES (13, 9, 11, '2026-01-01 00:00:00')`)
	exec(`INSERT INTO telegram_accounts (user_id, telegram_id) VALUES (7, 123456)`)
	exec(`INSERT INTO invites (id, email, role, token, created_by_id) VALUES (2, 'x@example.com', 'reader', 'tok', 9)`)
	exec(`INSERT INTO registration_requests (id, email, message, status, handled_by_id) VALUES (3, 'r@example.com', 'пустите', 'approved', 9)`)
	exec(`INSERT INTO genre_groups (code, title_ru, title_en) VALUES ('fantasy', 'Фэнтези', 'Fantasy')`)
	// Ручные жанры книги: жанр уже есть в справочнике, связь своя.
	var genreID int64
	if err := qr(s, ctx, "SELECT id FROM genres WHERE code = 'sf'").Scan(&genreID); err != nil {
		t.Fatalf("жанр sf из baseline: %v", err)
	}
	exec(`INSERT INTO book_genres (book_id, genre_id) VALUES (?, ?)`, r1.BookID, genreID)
	exec(`UPDATE books SET genres_manual = 1 WHERE id = ?`, r1.BookID)
	exec(`INSERT INTO genre_aliases (code, genre_id) VALUES ('sci-fi-test', ?)`, genreID)
	// Брендинг с логотипом (бинарная колонка) и почта.
	exec(`UPDATE branding SET title = 'Библиотека', logo = ?, logo_type = 'image/png' WHERE id = 1`, []byte{0x89, 'P', 'N', 'G', 0x00, 0xff})
	exec(`INSERT INTO mail_smtp (id, enabled, host, port) VALUES (1, TRUE, 'smtp.example.com', 587)`)
	// Сессии в копию не входят.
	exec(`INSERT INTO sessions (id, user_id, expires_at) VALUES ('sess-1', 7, CURRENT_TIMESTAMP)`)

	snap, err := st.UserDataDump(ctx)
	if err != nil {
		t.Fatalf("dump: %v", err)
	}
	if snap.Format != UserDataFormat || snap.FormatVersion != UserDataFormatVersion {
		t.Fatalf("формат снимка: %q v%d", snap.Format, snap.FormatVersion)
	}
	if len(snap.Books) != 2 {
		t.Fatalf("скелетов книг: %d, ожидалось 2", len(snap.Books))
	}
	foundSessions := false
	for _, dt := range snap.Tables {
		if dt.Name == "sessions" {
			foundSessions = true
		}
	}
	if foundSessions {
		t.Fatal("сессии не должны попадать в копию")
	}
	sawSF := false
	for _, bg := range snap.BookGenres {
		if bg.Genre == "sf" && bg.BookKey == "k:k1:aaa" {
			sawSF = true
		}
	}
	if !sawSF {
		t.Fatalf("ручные жанры в снимке: %+v", snap.BookGenres)
	}
	sawAlias := false
	for _, ga := range snap.GenreAliases {
		if ga.Alias == "sci-fi-test" && ga.Genre == "sf" {
			sawAlias = true
		}
	}
	if !sawAlias {
		t.Fatalf("привязки жанров в снимке: %+v", snap.GenreAliases)
	}

	// Снимок переживает сериализацию в JSON (файл копии).
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var loaded UserData
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	// Пока копия лежала, в библиотеке появилась другая книга: она к
	// пользовательским данным не относится и после восстановления остаётся.
	touchBook(t, root, "a", "orphan.fb2")
	if _, err := st.ImportBook(ctx, keyedBook("a", "orphan.fb2", "k9:zzz")); err != nil {
		t.Fatal(err)
	}
	if err := st.RestoreUserData(ctx, &loaded); err != nil {
		t.Fatalf("restore: %v", err)
	}

	// Пользователи вернулись как были.
	var users int
	if err := qr(s, ctx, "SELECT COUNT(*) FROM users").Scan(&users); err != nil {
		t.Fatal(err)
	}
	if users != 2 {
		t.Fatalf("пользователей после восстановления: %d, ожидалось 2", users)
	}
	var voice string
	if err := qr(s, ctx, "SELECT read_voice FROM users WHERE id = 9").Scan(&voice); err != nil || voice != "ermil" {
		t.Fatalf("профиль пользователя 9: voice=%q err=%v", voice, err)
	}

	// Библиотека не тронута: книга на месте вместе с метаданными, а книга,
	// появившаяся после копии, никуда не делась (она не пользовательские
	// данные). Восстановление не заставляет пересканировать библиотеку.
	var key string
	var title string
	if err := qr(s, ctx, "SELECT content_key, title FROM books WHERE id = ?", r1.BookID).Scan(&key, &title); err != nil {
		t.Fatalf("книга после восстановления: %v", err)
	}
	if key != "k1:aaa" || title != "Книга" {
		t.Fatalf("книга изменилась: ключ %q, название %q", key, title)
	}
	var orphanLeft int
	if err := qr(s, ctx, "SELECT COUNT(*) FROM books WHERE content_key = 'k9:zzz'").Scan(&orphanLeft); err != nil {
		t.Fatal(err)
	}
	if orphanLeft != 1 {
		t.Fatalf("книги, появившиеся после копии, должны остаться: %d", orphanLeft)
	}

	// Полки, закладки, оценки, отзывы и скачивания указывают на нужные книги.
	checkBook := func(q string, wantKey string, args ...any) {
		t.Helper()
		var got string
		if err := qr(s, ctx, q, args...).Scan(&got); err != nil {
			t.Fatalf("check %q: %v", q, err)
		}
		if got != wantKey {
			t.Fatalf("%q: книга с ключом %q, ожидалась %q", q, got, wantKey)
		}
	}
	checkBook(`SELECT b.content_key FROM bookshelf s JOIN books b ON b.id = s.book_id WHERE s.user_id = 7`, "k1:aaa")
	checkBook(`SELECT b.content_key FROM bookmarks k JOIN books b ON b.id = k.book_id WHERE k.user_id = 7 AND k.note = 'заметка'`, "k2:bbb")
	checkBook(`SELECT b.content_key FROM book_ratings r JOIN books b ON b.id = r.book_id WHERE r.user_id = 7 AND r.score = 5`, "k1:aaa")
	checkBook(`SELECT b.content_key FROM book_comments c JOIN books b ON b.id = c.book_id WHERE c.user_id = 9`, "k2:bbb")
	checkBook(`SELECT b.content_key FROM downloads d JOIN books b ON b.id = d.book_id WHERE d.user_id = 7`, "k1:aaa")

	// Ручные жанры и привязки групп жанров.
	checkBook(`SELECT b.content_key FROM book_genres bg JOIN books b ON b.id = bg.book_id JOIN genres g ON g.id = bg.genre_id WHERE g.code = 'sf'`, "k1:aaa")
	var manual int
	if err := qr(s, ctx, `SELECT genres_manual FROM books WHERE content_key = 'k1:aaa'`).Scan(&manual); err != nil || manual != 1 {
		t.Fatalf("пометка ручных жанров: %d, err=%v", manual, err)
	}
	var aliasGenre string
	if err := qr(s, ctx, `SELECT g.code FROM genre_aliases ga JOIN genres g ON g.id = ga.genre_id WHERE ga.code = 'sci-fi-test'`).Scan(&aliasGenre); err != nil || aliasGenre != "sf" {
		t.Fatalf("привязка жанра: %q err=%v", aliasGenre, err)
	}

	// Логотип (бинарные данные), настройки, почта, переписка.
	logo, _, err := st.BrandingLogo(ctx)
	if err != nil {
		t.Fatalf("логотип: %v", err)
	}
	if len(logo) != 6 || logo[0] != 0x89 || logo[5] != 0xff {
		t.Fatalf("логотип искажён: %v", logo)
	}
	if v, err := st.GetSetting(ctx, "site.title"); err != nil || v != "Моя библиотека" {
		t.Fatalf("настройка: %q err=%v", v, err)
	}
	var body string
	if err := qr(s, ctx, "SELECT body FROM dm_messages WHERE conversation_id = 11").Scan(&body); err != nil || body != "привет" {
		t.Fatalf("сообщение: %q err=%v", body, err)
	}
	var sub int
	if err := qr(s, ctx, "SELECT COUNT(*) FROM user_subscriptions WHERE user_id = 7").Scan(&sub); err != nil || sub != 1 {
		t.Fatalf("подписки: %d err=%v", sub, err)
	}

	// После восстановления база рабочая: новый пользователь и новая книга
	// вставляются без конфликтов идентификаторов.
	exec(`INSERT INTO users (username, email, password_hash, role) VALUES ('carol', 'c@example.com', 'hash-c', 'reader')`)
	touchBook(t, root, "c", "three.fb2")
	if _, err := st.ImportBook(ctx, keyedBook("c", "three.fb2", "k3:ccc")); err != nil {
		t.Fatalf("импорт новой книги после восстановления: %v", err)
	}
}

// Книга из копии (скелет) после сканирования получает метаданные в ту же
// запись: полки и закладки остаются привязанными.
func TestRestoreSkeletonPickedUpByScan(t *testing.T) {
	ctx := context.Background()
	s, root := newUserDataTestStore(t)
	st := Store(s)

	// Книга была в библиотеке, попала на полку, затем база снесена и
	// восстановлена из копии до сканирования.
	touchBook(t, root, "a", "one.fb2")
	r, err := st.ImportBook(ctx, keyedBook("a", "one.fb2", "k1:aaa"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ex(s, ctx, `INSERT INTO users (id, username, email, password_hash, role) VALUES (7, 'anna', 'a@example.com', 'h', 'reader')`); err != nil {
		t.Fatal(err)
	}
	if _, err := ex(s, ctx, `INSERT INTO bookshelf (user_id, book_id) VALUES (7, ?)`, r.BookID); err != nil {
		t.Fatal(err)
	}
	snap, err := st.UserDataDump(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RestoreUserData(ctx, snap); err != nil {
		t.Fatal(err)
	}

	// Сканирование нашло ту же книгу (ключ содержимого тот же, файл на месте).
	res, err := st.ImportBook(ctx, IngestBook{
		RelPath: "a", BookPath: "a", Filename: "one.fb2", Format: "fb2",
		Size: 14, Title: "Настоящее название", ContentKey: "k1:aaa",
	})
	if err != nil {
		t.Fatalf("скан после восстановления: %v", err)
	}
	if res.Created {
		t.Fatal("скан не должен создавать вторую книгу с тем же ключом содержимого")
	}
	var id int64
	var title string
	if err := qr(s, ctx, "SELECT id, title FROM books WHERE content_key = 'k1:aaa'").Scan(&id, &title); err != nil {
		t.Fatal(err)
	}
	if res.BookID != id {
		t.Fatalf("скан обновил %d, а скелет имеет id %d", res.BookID, id)
	}
	if title != "Настоящее название" {
		t.Fatalf("метаданные не подтянулись: title=%q", title)
	}
	// Полка по-прежнему указывает на эту книгу.
	var shelfKey string
	if err := qr(s, ctx, `SELECT b.content_key FROM bookshelf sh JOIN books b ON b.id = sh.book_id WHERE sh.user_id = 7`).Scan(&shelfKey); err != nil {
		t.Fatalf("полка после скана: %v", err)
	}
	if shelfKey != "k1:aaa" {
		t.Fatalf("полка указывает на книгу %q", shelfKey)
	}
}

// qr и ex — запросы теста с заполнителями «?» (см. testBind).
func qr(s *DBStore, ctx context.Context, q string, args ...any) *sql.Row {
	return s.db.QueryRowContext(ctx, testBind(s, q), args...)
}

func ex(s *DBStore, ctx context.Context, q string, args ...any) (sql.Result, error) {
	return s.db.ExecContext(ctx, testBind(s, q), args...)
}

// testBind подставляет заполнители: в тестах запросы пишутся с «?», а
// PostgreSQL ждёт $1, $2, ...
func testBind(s *DBStore, q string) string {
	if s.kind != config.DBPostgres {
		return q
	}
	var b strings.Builder
	n := 0
	for _, r := range q {
		if r == '?' {
			n++
			fmt.Fprintf(&b, "$%d", n)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Восстановление в чистую библиотеку: книг в базе нет, поэтому они
// заводятся скелетами (метаданные вернёт сканирование), а полки, закладки
// и ручные жанры указывают на эти скелеты.
func TestUserDataRestoreIntoSkeletons(t *testing.T) {
	if os.Getenv("EOPDS_TEST_POSTGRES_DSN") != "" {
		t.Skip("нужны две независимые базы, с одним PostgreSQL так не выйдет")
	}
	ctx := context.Background()
	src, root := newUserDataTestStore(t)
	touchBook(t, root, "a", "one.fb2")
	r, err := src.ImportBook(ctx, keyedBook("a", "one.fb2", "k1:aaa"))
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := ex(src, ctx, q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	exec(`INSERT INTO users (id, username, email, password_hash, role, is_root, is_active) VALUES (7, 'anna', 'a@example.com', 'hash-a', 'reader', FALSE, TRUE)`)
	exec(`INSERT INTO bookshelf (user_id, book_id) VALUES (7, ?)`, r.BookID)
	exec(`INSERT INTO bookmarks (id, user_id, book_id, position, note) VALUES (3, 7, ?, '0.42', 'заметка')`, r.BookID)
	exec(`INSERT INTO book_genres (book_id, genre_id) SELECT ?, id FROM genres WHERE code = 'sf'`, r.BookID)
	exec(`UPDATE books SET genres_manual = 1 WHERE id = ?`, r.BookID)

	snap, err := Store(src).UserDataDump(ctx)
	if err != nil {
		t.Fatalf("dump: %v", err)
	}
	if len(snap.Books) != 1 || !snap.Books[0].ManualGenres {
		t.Fatalf("скелеты снимка: %+v", snap.Books)
	}

	// Вторая база: чистая библиотека (у SQLite-хелпера общая in-memory
	// база на процесс, поэтому открываем отдельную).
	dstRoot := t.TempDir()
	cfg := config.Config{DBType: config.DBSQLite, DBPath: "file:restoreSkeletons?mode=memory&cache=shared", RootLib: dstRoot}
	dstStore, err := Open(ctx, cfg, nopLogger{})
	if err != nil {
		t.Fatalf("open second store: %v", err)
	}
	t.Cleanup(func() { _ = dstStore.Close() })
	dst := dstStore.(*DBStore)
	if err := Store(dst).RestoreUserData(ctx, snap); err != nil {
		t.Fatalf("restore: %v", err)
	}
	var id int64
	var title string
	if err := qr(dst, ctx, "SELECT id, title FROM books WHERE content_key = 'k1:aaa'").Scan(&id, &title); err != nil {
		t.Fatalf("книга-скелет: %v", err)
	}
	if title != "" {
		t.Errorf("скелет не должен нести метаданные: title=%q", title)
	}
	var shelfKey string
	if err := qr(dst, ctx, `SELECT b.content_key FROM bookshelf s JOIN books b ON b.id = s.book_id WHERE s.user_id = 7`).Scan(&shelfKey); err != nil {
		t.Fatalf("полка: %v", err)
	}
	if shelfKey != "k1:aaa" {
		t.Errorf("полка указывает на %q, ожидалась k1:aaa", shelfKey)
	}
	var manual int
	if err := qr(dst, ctx, "SELECT genres_manual FROM books WHERE id = ?", id).Scan(&manual); err != nil || manual != 1 {
		t.Errorf("пометка ручных жанров: %d, err=%v", manual, err)
	}
	var genre string
	if err := qr(dst, ctx, `SELECT g.code FROM book_genres bg JOIN genres g ON g.id = bg.genre_id WHERE bg.book_id = ?`, id).Scan(&genre); err != nil || genre != "sf" {
		t.Errorf("ручной жанр скелета: %q err=%v", genre, err)
	}
}
