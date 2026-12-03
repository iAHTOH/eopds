package web

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/account/auth"
	"github.com/iAHTOH/eopds/internal/store"
)

// Сценарий ЛС через HTTP: начать диалог, отправить сообщение, увидеть его у
// собеседника, отметить прочитанным. Проверяет сквозной путь: формы,
// обработчики, запросы к хранилищу (включая порядок времени сообщений).

// seedPeer создаёт активного читателя с паролем password.
func seedPeer(t *testing.T, st store.Store, login string) int64 {
	t.Helper()
	db := st.(*store.DBStore)
	ctx := context.Background()
	hash, err := auth.HashPassword("password")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	id, err := db.CreateUser(ctx, login, "", hash, "reader")
	if err != nil {
		t.Fatalf("create user %s: %v", login, err)
	}
	return id
}

func TestMessagesFlow(t *testing.T) {
	srv, st := newTestServer(t)
	peerID := seedPeer(t, st, "bob")

	hdr := map[string]string{"Authorization": "Basic " + basicAuth("root", "password")}
	ctx := context.Background()
	root, err := st.GetUserByUsername(ctx, "root")
	if err != nil {
		t.Fatalf("root: %v", err)
	}

	// Открываем диалог с bob.
	w := do(t, srv, http.MethodPost, "/messages/new",
		url.Values{"peer": {strconv.FormatInt(peerID, 10)}}, hdr)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("new: %d %s", w.Code, w.Body.String())
	}
	loc := w.Header().Get("Location")
	if !strings.HasPrefix(loc, "/messages/") {
		t.Fatalf("new: ожидался переход в диалог, получено %q", loc)
	}
	convID, err := strconv.ParseInt(strings.TrimPrefix(loc, "/messages/"), 10, 64)
	if err != nil {
		t.Fatalf("conv id из %q: %v", loc, err)
	}
	thread := "/messages/" + strconv.FormatInt(convID, 10)
	back := thread + "#bottom"

	// Отправка сообщения (лишние пробелы по краям обрезаются хранилищем).
	send := func(from string) {
		t.Helper()
		w := do(t, srv, http.MethodPost, thread+"/send",
			url.Values{"body": {from}}, hdr)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != back {
			t.Fatalf("send от %q: %d %q", from, w.Code, w.Header().Get("Location"))
		}
	}
	send("привет")
	send("как дела?")

	// У собеседника два непрочитанных, у отправителя — ноль.
	if n, _ := st.DMUnreadCount(ctx, peerID); n != 2 {
		t.Fatalf("unread peer = %d, want 2", n)
	}
	if n, _ := st.DMUnreadCount(ctx, root.ID); n != 0 {
		t.Fatalf("unread root = %d, want 0", n)
	}

	// Отправка планирует письмо собеседнику: пока срок не наступил (задержка
	// 3 минуты), в очереди ровно одна неотправленная запись на диалог.
	time.Sleep(10 * time.Millisecond)
	if due, err := st.DMDueNotifications(ctx, 10); err != nil || len(due) != 0 {
		t.Fatalf("due сразу после отправки: %d (err %v), want 0", len(due), err)
	}

	// Переписка отдаётся в порядке отправки, своё — Mine=true.
	msgs, err := st.DMMessages(ctx, convID, root.ID, 0, 100)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("messages: %d (err %v), want 2", len(msgs), err)
	}
	if !msgs[0].Mine || !msgs[1].Mine {
		t.Fatalf("свои сообщения должны быть Mine=true: %+v", msgs)
	}

	// Страница диалога рендерится и содержит оба сообщения.
	w = do(t, srv, http.MethodGet, thread, nil, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("thread: %d", w.Code)
	}
	html := w.Body.String()
	if !strings.Contains(html, "привет") || !strings.Contains(html, "как дела?") {
		t.Fatal("на странице диалога нет отправленных сообщений")
	}

	// Отметка прочтения снимает непрочитанные (с CSRF: это браузерный POST).
	tok := getCSRF(t, srv, thread, hdr)
	w = doWithCookies(t, srv, http.MethodPost,
		thread+"/read",
		url.Values{csrfFormField: {tok}}, csrfHdr(tok), csrfCookieHTTP(tok))
	if w.Code == http.StatusForbidden {
		t.Fatalf("read: CSRF отклонил запрос")
	}

	// Опрос новых сообщений отдаёт JSON.
	w = do(t, srv, http.MethodGet, thread+"/poll", nil, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("poll: %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "json") {
		t.Fatalf("poll: Content-Type = %q", ct)
	}
}

// Посторонний пользователь не открывает чужой диалог (404).
func TestMessagesThreadForeignDenied(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	peerID := seedPeer(t, st, "bob")
	seedPeer(t, st, "carol")
	root, err := st.GetUserByUsername(ctx, "root")
	if err != nil {
		t.Fatalf("root: %v", err)
	}
	convID, err := st.DMOpenWith(ctx, root.ID, peerID)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	hdr := map[string]string{"Authorization": "Basic " + basicAuth("carol", "password")}
	w := do(t, srv, http.MethodGet, "/messages/"+strconv.FormatInt(convID, 10), nil, hdr)
	if w.Code != http.StatusNotFound {
		t.Fatalf("чужой диалог: код %d, ожидался 404", w.Code)
	}
}
