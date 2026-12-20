package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/comms/telegram"
	"github.com/iAHTOH/eopds/internal/store"
)

type telegramRecorder struct {
	polling     chan struct{}
	stopped     chan struct{}
	name        string
	usernameErr error
	text        string
	buttons     []telegram.Button
	chats       []int64
	files       []string
	bodies      []string
}

func (r *telegramRecorder) Username(context.Context) (string, error) { return r.name, r.usernameErr }
func (r *telegramRecorder) Updates(ctx context.Context, _ int64) ([]telegram.Update, error) {
	close(r.polling)
	<-ctx.Done()
	if r.stopped != nil {
		close(r.stopped)
	}
	return nil, ctx.Err()
}
func (r *telegramRecorder) AnswerCallback(context.Context, string) error { return nil }

func (r *telegramRecorder) SendMessage(_ context.Context, chatID int64, text string, buttons []telegram.Button) error {
	r.chats = append(r.chats, chatID)
	r.text, r.buttons = text, buttons
	return nil
}

func (r *telegramRecorder) SendDocument(_ context.Context, chatID int64, name string, file io.Reader, _ int64) error {
	data, err := io.ReadAll(file)
	r.chats = append(r.chats, chatID)
	r.files = append(r.files, name)
	r.bodies = append(r.bodies, string(data))
	return err
}

func TestTelegramLinkSearchAndReceiveBook(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := t.Context()
	api := &telegramRecorder{polling: make(chan struct{}), name: "eopds_test_bot"}
	srv.cfg.TelegramBotToken = "100:fixture"
	srv.newTelegramClient = func(string) telegramAPI { return api }
	uid, err := st.CreateManagedUser(ctx, "readertelegram", "", "user-test-hash", "reader", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.(*store.DBStore).DB().ExecContext(ctx, "UPDATE users SET allow_adult = 0 WHERE id = ?", uid); err != nil {
		t.Fatal(err)
	}
	session, err := newSessionID()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(ctx, session, uid, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	const csrf = "telegram-csrf-test"
	request := func(method, path string, signedIn, withCSRF bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		if signedIn {
			req.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
		}
		if withCSRF {
			req.AddCookie(&http.Cookie{Name: csrfCookieName, Value: csrfCookieValue(csrf, uid)})
			req.Header.Set(csrfHeaderName, csrf)
		}
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, req)
		return w
	}

	const linkPath = "/settings/profile/telegram/link"
	if w := request(http.MethodGet, "/settings/profile", true, false); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `id="telegram"`) || strings.Contains(w.Body.String(), linkPath) ||
		!strings.Contains(w.Body.String(), srv.i18n.Translator("en")("telegram.not_configured")) {
		t.Fatalf("profile didn't explain why bot linking is unavailable: %d", w.Code)
	}
	t.Cleanup(srv.StartTelegram(ctx))
	select {
	case <-api.polling:
	case <-time.After(5 * time.Second):
		t.Fatal("Telegram bot did not start polling")
	}
	if w := request(http.MethodPost, linkPath, false, false); !strings.HasPrefix(w.Header().Get("Location"), "/login?") {
		t.Fatalf("guest link returned %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := request(http.MethodPost, linkPath, true, false); w.Code != http.StatusForbidden {
		t.Fatalf("link without CSRF returned %d", w.Code)
	}
	if w := request(http.MethodGet, "/settings/profile", true, false); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `action="`+linkPath+`" target="_blank" rel="noopener noreferrer"`) {
		t.Fatalf("profile didn't show a new-tab linking form: %d", w.Code)
	}
	newLink := func() string {
		t.Helper()
		w := request(http.MethodPost, linkPath, true, true)
		link, err := url.Parse(w.Header().Get("Location"))
		if w.Code != http.StatusSeeOther || err != nil || link.Scheme != "https" || link.Host != "t.me" || link.Path != "/eopds_test_bot" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("invalid bot redirect: %d, %v", w.Code, err)
		}
		return link.Query().Get("start")
	}
	oldCode, code := newLink(), newLink()
	if oldCode == code || len(code) != 43 {
		t.Fatal("expected a fresh link code")
	}
	const telegramID = int64(4_000_000_001)
	sender := telegram.User{ID: telegramID, LanguageCode: "ru"}
	private := telegram.Chat{ID: telegramID, Type: "private"}
	message := func(chat telegram.Chat, from telegram.User, text string) {
		t.Helper()
		update := telegram.Update{Message: &telegram.Message{From: &from, Chat: chat, Text: text}}
		if err := srv.handleTelegramUpdate(ctx, api, update); err != nil {
			t.Fatal(err)
		}
	}
	message(telegram.Chat{ID: -1001, Type: "supergroup"}, sender, "/start "+code)
	if len(api.chats) != 0 {
		t.Fatal("group update received a response")
	}
	message(private, sender, "/start "+oldCode)
	if _, err := st.TelegramUser(ctx, telegramID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("superseded link worked: %v", err)
	}
	message(private, sender, "/start "+code)
	linked, err := st.TelegramUser(ctx, telegramID)
	if err != nil || linked.ID != uid {
		t.Fatalf("link did not resolve to reader: %v", err)
	}
	if w := request(http.MethodGet, "/settings/profile", true, false); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), `href="https://t.me/eopds_test_bot" target="_blank" rel="noopener noreferrer"`) {
		t.Fatalf("profile didn't show a new-tab bot link: %d", w.Code)
	}
	other := telegram.User{ID: telegramID + 1, LanguageCode: "ru"}
	message(telegram.Chat{ID: other.ID, Type: "private"}, other, "/start "+code)
	if _, err := st.TelegramUser(ctx, other.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("used link worked twice: %v", err)
	}

	dir := t.TempDir()
	addBook := func(filename, title string, restricted bool) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, filename), []byte("<FictionBook/>"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := st.ImportBook(ctx, store.IngestBook{
			BookPath: "//" + dir, RelPath: ".", Filename: filename, Format: "fb2", Title: title,
			Authors: []string{"Алексей Волков"}, SeriesTitle: "Река", Restricted: restricted,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	addBook("open.fb2", "Открытая книга", false)
	addBook("hidden.fb2", "Закрытая книга", true)
	choose := func() {
		t.Helper()
		if len(api.buttons) != 1 {
			t.Fatalf("got %d book buttons, want 1", len(api.buttons))
		}
		callback := telegram.Callback{ID: "test-callback", From: sender, Message: &telegram.Message{Chat: private}, Data: api.buttons[0].Data}
		if err := srv.handleTelegramUpdate(ctx, api, telegram.Update{Callback: &callback}); err != nil {
			t.Fatal(err)
		}
	}
	message(private, sender, "/author Волков")
	if len(api.buttons) != 2 {
		t.Fatalf("author search got %d books", len(api.buttons))
	}
	message(private, sender, "Закрытая")
	choose()
	if len(api.files) != 0 || !strings.Contains(api.text, "ограничен") {
		t.Fatalf("restricted book was not refused: files %v, text %q", api.files, api.text)
	}

	message(private, sender, "Открытая")
	choose()
	if len(api.files) != 1 || api.files[0] != "Открытая книга.fb2" || api.bodies[0] != "<FictionBook/>" {
		t.Fatalf("wrong file delivered: %v %v", api.files, api.bodies)
	}
	page, err := st.ShelfBooks(ctx, uid, 1, 5)
	if err != nil || len(page.Items) != 1 || page.Items[0].Title != "Открытая книга" {
		t.Fatalf("book not recorded on shelf: %+v, %v", page, err)
	}
	if err := st.SetUserActive(ctx, uid, false); err != nil {
		t.Fatal(err)
	}
	message(private, sender, "Открытая")
	if len(api.buttons) != 0 || !strings.Contains(api.text, "Привязать Telegram") {
		t.Fatal("disabled user can still search")
	}
	if err := st.SetUserActive(ctx, uid, true); err != nil {
		t.Fatal(err)
	}
	if w := request(http.MethodPost, "/settings/profile/telegram/unlink", true, true); w.Code != http.StatusSeeOther {
		t.Fatalf("unlink returned %d", w.Code)
	}
	if _, err := st.TelegramUser(ctx, telegramID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unlink did not revoke access: %v", err)
	}
}
