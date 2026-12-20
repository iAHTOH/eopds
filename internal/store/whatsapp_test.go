package store

import (
	"errors"
	"testing"
	"time"
)

func TestSQLiteWhatsAppIdentity(t *testing.T) {
	checkWhatsAppIdentity(t, newTestStore(t))
}

func TestPostgresWhatsAppIdentity(t *testing.T) {
	st := newPostgresImportTestStore(t)
	for _, table := range []string{"user_subscriptions", "dm_notifications", "dm_conversations", "dm_participants", "dm_messages", "whatsapp_accounts", "whatsapp_addresses"} {
		if _, err := st.db.ExecContext(t.Context(), "CREATE TEMP TABLE "+table+" (LIKE public."+table+" INCLUDING ALL)"); err != nil {
			t.Fatal(err)
		}
	}
	checkWhatsAppIdentity(t, st)
}

func checkWhatsAppIdentity(t *testing.T, st Store) {
	t.Helper()
	ctx := t.Context()
	first, err := st.CreateManagedUser(ctx, "wa-first", "", "hash", "reader", false)
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.CreateManagedUser(ctx, "wa-second", "", "hash", "reader", false)
	if err != nil {
		t.Fatal(err)
	}
	const bot, otherBot = "15551234567", "15551234568"
	const addr, alt = "15551001111@s.whatsapp.net", "30000000000001@lid"
	expiry := time.Now().Add(time.Hour)
	if err := st.SaveWhatsAppLink(ctx, first, bot, "expired", time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.ClaimWhatsAppLink(ctx, bot, addr, addr, alt, "expired"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired claim: %v", err)
	}
	if err := st.SaveWhatsAppLink(ctx, first, bot, "first", expiry); err != nil {
		t.Fatal(err)
	}
	if err := st.ClaimWhatsAppLink(ctx, bot, addr, addr, alt, "first"); err != nil {
		t.Fatal(err)
	}
	if err := st.ClaimWhatsAppLink(ctx, bot, addr, addr, alt, "first"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("code was reusable: %v", err)
	}
	if err := st.SaveWhatsAppLink(ctx, second, bot, "second", expiry); err != nil {
		t.Fatal(err)
	}
	if err := st.ClaimWhatsAppLink(ctx, bot, alt, alt, addr, "second"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("same WhatsApp account was linked twice: %v", err)
	}
	if _, err := st.WhatsAppUser(ctx, otherBot, addr, alt); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a link worked with a different bot: %v", err)
	}
	if err := st.SetWhatsAppSubscriptions(ctx, first, bot, true, true); err != nil {
		t.Fatal(err)
	}
	conv, err := st.DMOpenWith(ctx, second, first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DMSend(ctx, conv, second, "Test message"); err != nil {
		t.Fatal(err)
	}
	if err := st.DMAddWhatsAppNotification(ctx, first, conv, -time.Minute); err != nil {
		t.Fatal(err)
	}
	if items, err := st.DMDueWhatsAppNotifications(ctx, bot, 10); err != nil || len(items) != 1 || items[0].WhatsAppChat != addr {
		t.Fatalf("WhatsApp queue: %v, %v", items, err)
	}
	if items, err := st.WhatsAppDigestRecipients(ctx, bot, NowMS()); err != nil || len(items) != 1 || items[0].Chat != addr {
		t.Fatalf("WhatsApp digest: %v, %v", items, err)
	}
	if err := st.SaveWhatsAppLink(ctx, first, otherBot, "new-bot", expiry); err != nil {
		t.Fatal(err)
	}
	if items, err := st.DMDueWhatsAppNotifications(ctx, bot, 10); err != nil || len(items) != 0 {
		t.Fatalf("previous bot retained a queue entry: %v, %v", items, err)
	}
	if err := st.ClaimWhatsAppLink(ctx, bot, alt, alt, addr, "second"); err != nil {
		t.Fatalf("rollback did not preserve the second code or the old address was left reserved: %v", err)
	}
}
