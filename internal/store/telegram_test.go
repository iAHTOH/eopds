package store

import (
	"errors"
	"testing"
	"time"
)

func TestTelegramLinkExpiresAndCannotBeReassigned(t *testing.T) {
	checkTelegramLinkOwnership(t, newTestStore(t))
}

func TestPostgresTelegramLink(t *testing.T) {
	st := newPostgresImportTestStore(t)
	for _, table := range []string{"user_subscriptions", "dm_notifications", "dm_conversations", "dm_participants", "dm_messages"} {
		if _, err := st.db.ExecContext(t.Context(), "CREATE TEMP TABLE "+table+" (LIKE public."+table+" INCLUDING ALL)"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.db.ExecContext(t.Context(), `CREATE TEMP TABLE telegram_accounts
		(LIKE public.telegram_accounts INCLUDING ALL,
		FOREIGN KEY (user_id) REFERENCES pg_temp.users(id) ON DELETE CASCADE)`); err != nil {
		t.Fatal(err)
	}
	checkTelegramLinkOwnership(t, st)
	ctx := t.Context()
	user, err := st.TelegramUser(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	sender, err := st.GetUserByUsername(ctx, "tg-second")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetTelegramSubscriptions(ctx, user.ID, true, true); err != nil {
		t.Fatal(err)
	}
	conv, err := st.DMOpenWith(ctx, sender.ID, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DMSend(ctx, conv, sender.ID, "notification test"); err != nil {
		t.Fatal(err)
	}
	if err := st.DMAddTelegramNotification(ctx, user.ID, conv, -time.Minute); err != nil {
		t.Fatal(err)
	}
	items, err := st.DMDueTelegramNotifications(ctx, 10)
	if err != nil || len(items) != 1 || items[0].TelegramID != 10 {
		t.Fatalf("Telegram queue: %v, %v", items, err)
	}
	digests, err := st.TelegramDigestRecipients(ctx, NowMS())
	if err != nil || len(digests) != 1 || digests[0].TelegramID != 10 {
		t.Fatalf("Telegram digest recipients: %v, %v", digests, err)
	}
}

func checkTelegramLinkOwnership(t *testing.T, st Store) {
	t.Helper()
	ctx := t.Context()
	first, err := st.CreateManagedUser(ctx, "tg-first", "", "test-hash", "reader", false)
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.CreateManagedUser(ctx, "tg-second", "", "test-hash", "reader", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTelegramLink(ctx, first, "expired-hash", time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.ClaimTelegramLink(ctx, 10, "expired-hash"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired link: %v", err)
	}
	validUntil := time.Now().Add(time.Minute)
	if err := st.SaveTelegramLink(ctx, first, "first-hash", validUntil); err != nil {
		t.Fatal(err)
	}
	if err := st.ClaimTelegramLink(ctx, 10, "first-hash"); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTelegramLink(ctx, first, "other-hash", validUntil); !errors.Is(err, ErrTelegramLinked) {
		t.Fatalf("linked account generated another token: %v", err)
	}
	if err := st.SaveTelegramLink(ctx, second, "second-hash", validUntil); err != nil {
		t.Fatal(err)
	}
	if err := st.ClaimTelegramLink(ctx, 10, "second-hash"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("linked Telegram account moved to another user: %v", err)
	}
	user, err := st.TelegramUser(ctx, 10)
	if err != nil || user.ID != first {
		t.Fatalf("unexpected link: %+v, %v", user, err)
	}
	if err := st.UnlinkTelegram(ctx, second); err != nil {
		t.Fatal(err)
	}
	if err := st.ClaimTelegramLink(ctx, 11, "second-hash"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unlink did not invalidate a pending link: %v", err)
	}
}
