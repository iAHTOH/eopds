package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/store"
)

func TestTelegramSubscriptionsDeliverBothNotifications(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := t.Context()
	api := &telegramRecorder{polling: make(chan struct{}), name: "notify_test_bot"}
	srv.cfg.TelegramBotToken = "100:fixture"
	srv.newTelegramClient = func(string) telegramAPI { return api }
	t.Cleanup(srv.StartTelegram(ctx))
	select {
	case <-api.polling:
	case <-time.After(5 * time.Second):
		t.Fatal("bot did not start")
	}
	uid, err := st.CreateManagedUser(ctx, "tg-recipient", "", "hash", "reader", false)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := st.CreateManagedUser(ctx, "tg-sender", "", "hash", "reader", false)
	if err != nil {
		t.Fatal(err)
	}
	const telegramID = int64(4_000_000_003)
	if err := st.SaveTelegramLink(ctx, uid, "test-link", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := st.ClaimTelegramLink(ctx, telegramID, "test-link"); err != nil {
		t.Fatal(err)
	}
	session, err := newSessionID()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(ctx, session, uid, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	const csrf = "notify-test"
	sess := &http.Cookie{Name: sessionCookie, Value: session}
	csrfCookie := &http.Cookie{Name: csrfCookieName, Value: csrfCookieValue(csrf, uid)}
	w := doWithCookies(t, srv, http.MethodGet, "/settings/profile", nil, nil, sess)
	if !strings.Contains(w.Body.String(), `action="/settings/profile/telegram/notifications"`) {
		t.Fatal("notification form missing for a linked user")
	}
	w = doWithCookies(t, srv, http.MethodPost, "/settings/profile/telegram/notifications",
		url.Values{"direct_messages": {"1"}, "new_books": {"1"}}, map[string]string{csrfHeaderName: csrf}, sess, csrfCookie)
	if w.Code != http.StatusSeeOther || !hasFlash(w.Result(), "profile", "ok", "telegram.notify_saved") {
		t.Fatalf("saving subscriptions: %d", w.Code)
	}
	conv, err := st.DMOpenWith(ctx, peer, uid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DMSend(ctx, conv, peer, "message contents stay on site"); err != nil {
		t.Fatal(err)
	}
	if err := st.DMAddNotification(ctx, uid, conv, -time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := st.DMAddTelegramNotification(ctx, uid, conv, -time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ImportBook(ctx, store.IngestBook{RelPath: ".", Filename: "arrived.fb2", Format: "fb2", Title: "New arrival"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.(*store.DBStore).DB().ExecContext(ctx,
		"UPDATE user_subscriptions SET last_notified_ms = ? WHERE kind = ?", time.Now().Add(-25*time.Hour).UnixMilli(), store.SubscriptionTelegramNewBooks); err != nil {
		t.Fatal(err)
	}
	if count := srv.sendTelegramNotifications(ctx, st); count != 2 || len(api.chats) != 2 || api.chats[0] != telegramID || api.chats[1] != telegramID || !strings.Contains(api.text, "New arrival") {
		t.Fatalf("expected DM and digest in chat %d, got %d: %v, %q", telegramID, count, api.chats, api.text)
	}
	if count := srv.sendTelegramNotifications(ctx, st); count != 0 {
		t.Fatalf("repeated notifications: %d", count)
	}
	if due, err := st.DMDueNotifications(ctx, 10); err != nil || len(due) != 1 {
		t.Fatalf("Telegram delivery affected the mail queue: %v, %v", due, err)
	}
	if err := st.UnlinkTelegram(ctx, uid); err != nil {
		t.Fatal(err)
	}
	if subs, err := st.GetSubscriptions(ctx, uid); err != nil || subs[store.SubscriptionTelegramDM] || subs[store.SubscriptionTelegramNewBooks] {
		t.Fatalf("Telegram opt-ins remain after unlinking: %v, %v", subs, err)
	}
}
