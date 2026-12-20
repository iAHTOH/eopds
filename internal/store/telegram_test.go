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
	if _, err := st.db.ExecContext(t.Context(), `CREATE TEMP TABLE telegram_accounts
		(LIKE public.telegram_accounts INCLUDING ALL,
		FOREIGN KEY (user_id) REFERENCES pg_temp.users(id) ON DELETE CASCADE)`); err != nil {
		t.Fatal(err)
	}
	checkTelegramLinkOwnership(t, st)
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
