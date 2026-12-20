package store

import (
	"context"
	"testing"
	"time"
)

// Тесты личных сообщений и подписок (миграция 11).

// createDMUser создаёт пользователя и возвращает его id.
func createDMUser(t *testing.T, st Store, name string) int64 {
	t.Helper()
	id, err := st.(*DBStore).CreateUser(context.Background(), name, name+"@example.com", "hash", "reader")
	if err != nil {
		t.Fatalf("create user %q: %v", name, err)
	}
	return id
}

// TestDMDirectFlow — основной сценарий: диалог, отправка, непрочитанные,
// прочтение, повторное открытие того же диалога.
func TestDMDirectFlow(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	a := createDMUser(t, st, "alice")
	b := createDMUser(t, st, "bob")

	conv, err := st.DMOpenWith(ctx, a, b)
	if err != nil {
		t.Fatalf("open conversation: %v", err)
	}
	// Повторное открытие той же пары (и в обратном порядке) — тот же диалог.
	if again, err := st.DMOpenWith(ctx, b, a); err != nil || again != conv {
		t.Fatalf("reopen: id=%d err=%v, want %d", again, err, conv)
	}

	if _, err := st.DMSend(ctx, conv, a, "привет"); err != nil {
		t.Fatalf("send: %v", err)
	}
	if _, err := st.DMSend(ctx, conv, a, "как дела?"); err != nil {
		t.Fatalf("send 2: %v", err)
	}

	// У получателя два непрочитанных, у отправителя — ноль.
	if n, err := st.DMUnreadCount(ctx, b); err != nil || n != 2 {
		t.Fatalf("unread b = %d (err %v), want 2", n, err)
	}
	if n, err := st.DMUnreadCount(ctx, a); err != nil || n != 0 {
		t.Fatalf("unread a = %d (err %v), want 0", n, err)
	}

	// Список диалогов получателя: превью последнего сообщения, чужие — новые.
	list, err := st.DMListConversations(ctx, b)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v (err %v)", list, err)
	}
	if list[0].PeerID != a || list[0].Preview != "как дела?" || list[0].LastFromMe {
		t.Fatalf("list item unexpected: %+v", list[0])
	}

	// Ответ в обратную сторону: у отправителя появляется одно непрочитанное.
	if _, err := st.DMSend(ctx, conv, b, "нормально"); err != nil {
		t.Fatalf("reply: %v", err)
	}
	if n, _ := st.DMUnreadCount(ctx, a); n != 1 {
		t.Fatalf("unread a after reply = %d, want 1", n)
	}

	// Прочтение и опрос: новые сообщения по afterID.
	msgs, err := st.DMMessages(ctx, conv, a, 0, 100)
	if err != nil || len(msgs) != 3 {
		t.Fatalf("messages: %d (err %v), want 3", len(msgs), err)
	}
	if msgs[2].Mine {
		t.Fatalf("last message should be from the peer, got Mine=true")
	}
	if err := st.DMMarkRead(ctx, conv, a, 0); err != nil {
		t.Fatalf("mark read: %v", err)
	}
	if n, _ := st.DMUnreadCount(ctx, a); n != 0 {
		t.Fatalf("unread a after read = %d, want 0", n)
	}
	newMsgs, err := st.DMMessages(ctx, conv, a, msgs[2].ID, 100)
	if err != nil || len(newMsgs) != 0 {
		t.Fatalf("after poll: %d messages (err %v), want 0", len(newMsgs), err)
	}
}

// TestDMStrangerDenied — посторонний пользователь не видит диалог.
func TestDMStrangerDenied(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	a := createDMUser(t, st, "alice")
	b := createDMUser(t, st, "bob")
	c := createDMUser(t, st, "carol")

	conv, err := st.DMOpenWith(ctx, a, b)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := st.DMSend(ctx, conv, a, "secret"); err != nil {
		t.Fatalf("send: %v", err)
	}
	if _, err := st.DMConversationInfo(ctx, conv, c); err == nil {
		t.Fatal("stranger must not see the conversation")
	}
	if _, err := st.DMMessages(ctx, conv, c, 0, 10); err == nil {
		t.Fatal("stranger must not read messages")
	}
	if _, err := st.DMSend(ctx, conv, c, "hi"); err == nil {
		t.Fatal("stranger must not send messages")
	}
	if n, _ := st.DMUnreadCount(ctx, c); n != 0 {
		t.Fatalf("stranger unread = %d, want 0", n)
	}
}

// TestDMHideAndReopen — «удалить у себя» скрывает диалог до нового сообщения.
func TestDMHideAndReopen(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	a := createDMUser(t, st, "alice")
	b := createDMUser(t, st, "bob")

	conv, err := st.DMOpenWith(ctx, a, b)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := st.DMSend(ctx, conv, a, "one"); err != nil {
		t.Fatalf("send: %v", err)
	}
	if err := st.DMHide(ctx, conv, b); err != nil {
		t.Fatalf("hide: %v", err)
	}
	if list, _ := st.DMListConversations(ctx, b); len(list) != 0 {
		t.Fatalf("hidden conversation still listed: %+v", list)
	}
	if n, _ := st.DMUnreadCount(ctx, b); n != 0 {
		t.Fatalf("hidden conversation counted as unread: %d", n)
	}
	// Новое сообщение возвращает диалог в список.
	if _, err := st.DMSend(ctx, conv, a, "two"); err != nil {
		t.Fatalf("send 2: %v", err)
	}
	if list, _ := st.DMListConversations(ctx, b); len(list) != 1 {
		t.Fatalf("conversation not restored: %+v", list)
	}
}

// TestDMNotifications — очередь писем: одно уведомление на диалог, учёт
// прочтения, заглушения и задержки.
func TestDMNotifications(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	a := createDMUser(t, st, "alice")
	b := createDMUser(t, st, "bob")

	conv, err := st.DMOpenWith(ctx, a, b)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := st.DMSend(ctx, conv, a, "hi bob"); err != nil {
		t.Fatalf("send: %v", err)
	}
	// Задержка не прошла — в очередь ничего не попадает.
	if err := st.DMAddNotification(ctx, b, conv, time.Hour); err != nil {
		t.Fatalf("plan: %v", err)
	}
	if items, err := st.DMDueNotifications(ctx, 10); err != nil || len(items) != 0 {
		t.Fatalf("due before delay: %d (err %v), want 0", len(items), err)
	}
	// Нулевая задержка — уведомление готово. Повторный вызов для той же
	// пары (пользователь, диалог) дубль не создаёт: в очереди уже есть
	// неотправленное уведомление, и срок у него не сдвигается.
	if err := st.DMAddNotification(ctx, b, conv, 0); err != nil {
		t.Fatalf("plan 2: %v", err)
	}
	if err := st.DMAddNotification(ctx, b, conv, 0); err != nil {
		t.Fatalf("plan 3: %v", err)
	}
	var queued int64
	if err := st.(*DBStore).db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM dm_notifications WHERE sent_at IS NULL").Scan(&queued); err != nil {
		t.Fatalf("count queue: %v", err)
	}
	if queued != 1 {
		t.Fatalf("queued notifications = %d, want 1", queued)
	}
	items, err := st.DMDueNotifications(ctx, 10)
	if err != nil || len(items) != 1 {
		t.Fatalf("due: %d (err %v), want 1", len(items), err)
	}
	if items[0].Count != 1 || items[0].Preview != "hi bob" {
		t.Fatalf("unexpected notification: %+v", items[0])
	}
	// Новое сообщение с меньшей задержкой ускоряет срок в очереди, а более
	// поздний срок его не отодвигает: письмо уходит, как только «созрело».
	if _, err := st.DMSend(ctx, conv, a, "hi again"); err != nil {
		t.Fatalf("send again: %v", err)
	}
	if err := st.DMAddNotification(ctx, b, conv, 0); err != nil {
		t.Fatalf("plan sooner: %v", err)
	}
	items, err = st.DMDueNotifications(ctx, 10)
	if err != nil || len(items) != 1 {
		t.Fatalf("due after sooner plan: %d (err %v), want 1", len(items), err)
	}
	if items[0].Preview != "hi again" || items[0].Count != 2 {
		t.Fatalf("unexpected notification after sooner plan: %+v", items[0])
	}
	// Очередь закрываем (как это делает фоновая рассылка).
	if err := st.DMMarkNotificationSent(ctx, items[0].ID, ""); err != nil {
		t.Fatalf("mark sent: %v", err)
	}
	if _, err := st.DMSend(ctx, conv, a, "hi bob"); err != nil {
		t.Fatalf("send for mute check: %v", err)
	}
	if err := st.DMAddNotification(ctx, b, conv, 0); err != nil {
		t.Fatalf("plan for mute check: %v", err)
	}

	// Заглушение отключает письма.
	if err := st.DMSetMuteEmail(ctx, conv, b, true); err != nil {
		t.Fatalf("mute: %v", err)
	}
	if items, _ := st.DMDueNotifications(ctx, 10); len(items) != 0 {
		t.Fatalf("muted conversation still notified: %+v", items)
	}
	if err := st.DMSetMuteEmail(ctx, conv, b, false); err != nil {
		t.Fatalf("unmute: %v", err)
	}
	// Прочтение снимает повод для письма.
	if err := st.DMMarkRead(ctx, conv, b, 0); err != nil {
		t.Fatalf("mark read: %v", err)
	}
	if items, _ := st.DMDueNotifications(ctx, 10); len(items) != 0 {
		t.Fatalf("read conversation still notified: %+v", items)
	}
}

// TestSubscriptionsAndNewBooks — подписка на новинки и выборка книг по дате.
func TestSubscriptionsAndNewBooks(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	uid, err := st.(*DBStore).CreateUser(ctx, "reader", "reader@example.com", "hash", "reader")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	// Без подтверждённого адреса получателем не становится.
	if err := st.SetSubscription(ctx, uid, SubscriptionNewBooks, true); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if rc, err := st.SubscriptionRecipients(ctx, SubscriptionNewBooks); err != nil || len(rc) != 0 {
		t.Fatalf("recipients before verify: %d (err %v), want 0", len(rc), err)
	}
	if _, err := st.SetEmailVerified(ctx, uid, "reader@example.com", time.Now().UnixMilli()); err != nil {
		t.Fatalf("verify: %v", err)
	}
	subs, err := st.GetSubscriptions(ctx, uid)
	if err != nil || !subs[SubscriptionNewBooks] {
		t.Fatalf("subscriptions: %v (err %v)", subs, err)
	}
	if rc, err := st.SubscriptionRecipients(ctx, SubscriptionNewBooks); err != nil || len(rc) != 1 {
		t.Fatalf("recipients: %d (err %v), want 1", len(rc), err)
	}

	// Новые книги: since отсекает старые.
	before := NowMS()
	importBook(t, st, "/lib/new1", "Новинка 1")
	importBook(t, st, "/lib/new2", "Новинка 2")
	books, err := st.BooksAddedSince(ctx, before, 10)
	if err != nil {
		t.Fatalf("books added since: %v", err)
	}
	if len(books) != 2 {
		t.Fatalf("books added since: %d, want 2", len(books))
	}
	if books, _ := st.BooksAddedSince(ctx, NowMS()+1000, 10); len(books) != 0 {
		t.Fatalf("future since returned %d books, want 0", len(books))
	}

	// Отписка.
	if err := st.SetSubscription(ctx, uid, SubscriptionNewBooks, false); err != nil {
		t.Fatalf("unsubscribe: %v", err)
	}
	if rc, _ := st.SubscriptionRecipients(ctx, SubscriptionNewBooks); len(rc) != 0 {
		t.Fatalf("recipients after unsubscribe: %d, want 0", len(rc))
	}
}
