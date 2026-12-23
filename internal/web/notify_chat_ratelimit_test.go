package web

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/comms/telegram"
	"github.com/iAHTOH/eopds/internal/store"
)

// chatRecipients заводит двух получателей личных уведомлений в Telegram со
// своими привязками и возвращает их telegram_id по порядку очереди.
func chatRecipients(t *testing.T, srv *Server, st store.Store) (int64, int64) {
	t.Helper()
	ctx := t.Context()
	ids := make([]int64, 0, 2)
	for i, telegramID := range []int64{4_100_000_001, 4_100_000_002} {
		uid, err := st.CreateManagedUser(ctx, "tg-limit-"+strconv.Itoa(i), "", "hash", "reader", false)
		if err != nil {
			t.Fatal(err)
		}
		link := "limit-link-" + strconv.Itoa(i)
		if err := st.SaveTelegramLink(ctx, uid, link, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := st.ClaimTelegramLink(ctx, telegramID, link); err != nil {
			t.Fatal(err)
		}
		if err := st.SetTelegramSubscriptions(ctx, uid, true, false); err != nil {
			t.Fatal(err)
		}
		peer, err := st.CreateManagedUser(ctx, "tg-peer-"+strconv.Itoa(i), "", "hash", "reader", false)
		if err != nil {
			t.Fatal(err)
		}
		conv, err := st.DMOpenWith(ctx, peer, uid)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.DMSend(ctx, conv, peer, "привет"); err != nil {
			t.Fatal(err)
		}
		if err := st.DMAddTelegramNotification(ctx, uid, conv, -time.Minute); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, telegramID)
	}
	return ids[0], ids[1]
}

func telegramDelivery(srv *Server, st store.Store, send func(context.Context, string, string) error) chatNotifier {
	return chatNotifier{
		channel: "telegram",
		direct:  st.DMDueTelegramNotifications,
		address: func(item store.DMDueNotification) string { return strconv.FormatInt(item.TelegramID, 10) },
		send:    send,
	}
}

// Ответ 429 с retry_after: рассылка ждёт указанное время, повторяет
// отправку этому же адресату и продолжает круг — второй получатель тоже
// получает уведомление, а доставленное не уходит повторно на следующем тике.
func TestChatBroadcastWaitsOn429(t *testing.T) {
	srv, st := newTestServer(t)
	first, second := chatRecipients(t, srv, st)

	var order []string
	waited := 0
	delivery := telegramDelivery(srv, st, func(_ context.Context, address, _ string) error {
		if address == strconv.FormatInt(first, 10) && waited == 0 {
			waited++
			return &telegram.APIError{Method: "sendMessage", Code: 429, RetryAfter: time.Second}
		}
		order = append(order, address)
		return nil
	})
	start := time.Now()
	if sent := srv.sendChatDMs(t.Context(), st, delivery, ""); sent != 2 {
		t.Fatalf("отправлено %d, ожидалось 2 (очередь: %v)", sent, order)
	}
	if elapsed := time.Since(start); elapsed < time.Second {
		t.Errorf("после 429 не ждали retry_after: прошло %v", elapsed)
	}
	if len(order) != 2 || order[0] != strconv.FormatInt(first, 10) || order[1] != strconv.FormatInt(second, 10) {
		t.Fatalf("получатели %v, ожидались оба по порядку очереди", order)
	}

	// Уведомления помечены отправленными: следующий круг пуст.
	calls := 0
	again := telegramDelivery(srv, st, func(context.Context, string, string) error {
		calls++
		return nil
	})
	if sent := srv.sendChatDMs(t.Context(), st, again, ""); sent != 0 || calls != 0 {
		t.Errorf("повторный круг: отправлено %d, вызовов %d — доставленное ушло снова", sent, calls)
	}
}

// Если Telegram просит подождать дольше предела, рассылка не ждёт: круг
// прерывается, второй получатель не получает сообщение в этом тике.
func TestChatBroadcastStopsOnLong429(t *testing.T) {
	srv, st := newTestServer(t)
	first, _ := chatRecipients(t, srv, st)

	calls := 0
	delivery := telegramDelivery(srv, st, func(_ context.Context, address, _ string) error {
		calls++
		if address == strconv.FormatInt(first, 10) {
			return &telegram.APIError{Method: "sendMessage", Code: 429, RetryAfter: time.Hour}
		}
		return nil
	})
	start := time.Now()
	if sent := srv.sendChatDMs(t.Context(), st, delivery, ""); sent != 0 {
		t.Errorf("отправлено %d, ожидалось 0", sent)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("рассылка ждала слишком долго: %v", elapsed)
	}
	if calls != 1 {
		t.Errorf("попыток %d, ожидалась 1 — длинный retry_after не повторяют", calls)
	}
}

// Попытки ограничены: при постоянном 429 с коротким retry_after делаем не
// больше chatSendAttempts попыток и прерываем круг.
func TestChatBroadcastAttemptsLimited(t *testing.T) {
	srv, st := newTestServer(t)
	first, _ := chatRecipients(t, srv, st)

	calls := 0
	delivery := telegramDelivery(srv, st, func(_ context.Context, address, _ string) error {
		calls++
		if address == strconv.FormatInt(first, 10) {
			return &telegram.APIError{Method: "sendMessage", Code: 429, RetryAfter: time.Second}
		}
		return nil
	})
	if sent := srv.sendChatDMs(t.Context(), st, delivery, ""); sent != 0 {
		t.Errorf("отправлено %d, ожидалось 0", sent)
	}
	if calls != chatSendAttempts {
		t.Errorf("попыток %d, ожидалось %d", calls, chatSendAttempts)
	}
}
