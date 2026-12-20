package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/comms/whatsapp"
	"github.com/iAHTOH/eopds/internal/store"
)

type whatsAppRecorder struct {
	status whatsapp.Status
	texts  []string
	chats  []string
	files  []string
}

func (b *whatsAppRecorder) Start(context.Context)   {}
func (b *whatsAppRecorder) Stop()                   {}
func (b *whatsAppRecorder) Status() whatsapp.Status { return b.status }
func (b *whatsAppRecorder) Logout(context.Context) error {
	b.status = whatsapp.Status{State: "off"}
	return nil
}
func (b *whatsAppRecorder) Pair() error {
	b.status = whatsapp.Status{State: "qr", QR: "only-admin-can-read-this-qr", Revision: 12}
	return nil
}

func (b *whatsAppRecorder) SendText(_ context.Context, bot, chat, text string) error {
	if b.status.Number != bot {
		return whatsapp.ErrOffline
	}
	b.texts = append(b.texts, text)
	b.chats = append(b.chats, chat)
	return nil
}

func (b *whatsAppRecorder) SendDocument(_ context.Context, bot, chat, name, mime string, file io.Reader, _ int64) error {
	if b.status.Number != bot {
		return whatsapp.ErrOffline
	}
	contents, err := io.ReadAll(file)
	b.files = append(b.files, name+" "+mime+" "+string(contents))
	b.chats = append(b.chats, chat)
	return err
}

func TestWhatsAppProfileSearchAndNotifications(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := t.Context()
	api := &whatsAppRecorder{status: whatsapp.Status{State: "off"}}
	srv.whatsapp = api
	csrf, admin, adminCSRF := adminSession(t, srv)
	const settings = "/settings/whatsapp"
	post := doWithCookies(t, srv, http.MethodPost, settings, url.Values{"action": {"pair"}},
		map[string]string{csrfHeaderName: csrf}, admin, adminCSRF)
	if post.Code != http.StatusSeeOther || api.status.State != "qr" {
		t.Fatalf("pair request: %d", post.Code)
	}
	page := doWithCookies(t, srv, http.MethodGet, "/settings?sec=whatsapp", nil, nil, admin)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `id="whatsapp-device"`) ||
		!strings.Contains(page.Body.String(), `/settings/whatsapp/qr?v=12`) || strings.Contains(page.Body.String(), api.status.QR) {
		t.Fatalf("unexpected WhatsApp settings page: %d", page.Code)
	}
	apiView := doWithCookies(t, srv, http.MethodGet, settings+"/status", nil, nil, admin)
	if apiView.Code != http.StatusOK || strings.Contains(apiView.Body.String(), api.status.QR) {
		t.Fatalf("invalid status response: %s", apiView.Body.String())
	}
	qr := doWithCookies(t, srv, http.MethodGet, settings+"/qr", nil, nil, admin)
	if qr.Code != http.StatusOK || qr.Header().Get("Content-Type") != "image/png" || qr.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("QR response: %d %v", qr.Code, qr.Header())
	}
	uid, err := st.CreateManagedUser(ctx, "wa-reader", "", "hash", "reader", false)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := st.CreateManagedUser(ctx, "wa-peer", "", "hash", "reader", false)
	if err != nil {
		t.Fatal(err)
	}
	db := st.(*store.DBStore).DB()
	if _, err := db.ExecContext(ctx, "UPDATE users SET allow_adult = 0 WHERE id = ?", uid); err != nil {
		t.Fatal(err)
	}
	const readerSession, readerCSRF = "whatsapp-reader-session", "whatsapp-csrf-token"
	if err := st.CreateSession(ctx, readerSession, uid, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	session := &http.Cookie{Name: sessionCookie, Value: readerSession}
	cookie := &http.Cookie{Name: csrfCookieName, Value: csrfCookieValue(readerCSRF, uid)}
	if w := doWithCookies(t, srv, http.MethodGet, settings+"/qr", nil, nil, session); w.Code != http.StatusForbidden {
		t.Fatalf("reader QR access: %d", w.Code)
	}
	const bot = "15551234567"
	api.status = whatsapp.Status{State: "connected", Number: bot}
	const profile = "/settings/profile/whatsapp"
	w := doWithCookies(t, srv, http.MethodGet, "/settings/profile", nil, nil, session)
	if !strings.Contains(w.Body.String(), profile+"/link") {
		t.Fatal("WhatsApp link missing from reader profile")
	}
	w = doWithCookies(t, srv, http.MethodPost, profile+"/link", nil, nil, session)
	if w.Code != http.StatusForbidden {
		t.Fatalf("link without CSRF: %d", w.Code)
	}
	header := map[string]string{csrfHeaderName: readerCSRF}
	w = doWithCookies(t, srv, http.MethodPost, profile+"/link", nil, header, session, cookie)
	href, err := url.Parse(w.Header().Get("Location"))
	if err != nil || w.Code != http.StatusSeeOther || href.Host != "wa.me" || href.Path != "/"+bot || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("invalid WhatsApp redirect: %d %v", w.Code, err)
	}
	const chat, lid = "15551110001@s.whatsapp.net", "30000000000000@lid"
	send := func(text string) {
		t.Helper()
		srv.handleWhatsAppMessage(ctx, whatsapp.Message{Bot: bot, Chat: chat, Sender: chat, Alternate: lid, Text: text})
	}
	send("A private message before linking")
	if len(api.texts) != 0 {
		t.Fatal("unlinked account received an unsolicited response")
	}
	send(href.Query().Get("text"))
	if user, err := st.WhatsAppUser(ctx, bot, lid, ""); err != nil || user.ID != uid {
		t.Fatalf("WhatsApp binding did not include both addresses: %v", err)
	}
	root := t.TempDir()
	importBook := func(title, filename string, restricted bool) int64 {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, filename), []byte("<FictionBook/>"), 0o600); err != nil {
			t.Fatal(err)
		}
		b, err := st.ImportBook(ctx, store.IngestBook{BookPath: "//" + root, RelPath: ".", Filename: filename,
			Format: "fb2", Title: title, Authors: []string{"Автор"}, SeriesTitle: "Серия", Restricted: restricted})
		if err != nil {
			t.Fatal(err)
		}
		return b.BookID
	}
	openID := importBook("Доступная книга", "open.fb2", false)
	restrictedID := importBook("Закрытая книга", "restricted.fb2", true)
	send("/author Автор")
	if got := api.texts[len(api.texts)-1]; !strings.Contains(got, "/book "+strconv.FormatInt(openID, 10)) || !strings.Contains(got, "Закрытая книга") {
		t.Fatalf("unexpected search results: %q", got)
	}
	send("/book " + strconv.FormatInt(restrictedID, 10))
	if len(api.files) != 0 || !strings.Contains(api.texts[len(api.texts)-1], "ограничен") {
		t.Fatal("restricted book was not refused")
	}
	send("/book " + strconv.FormatInt(openID, 10))
	if len(api.files) != 1 || !strings.Contains(api.files[0], "Доступная книга.fb2") || !strings.HasSuffix(api.files[0], "<FictionBook/>") {
		t.Fatalf("unexpected document delivered: %v", api.files)
	}
	if page, err := st.ShelfBooks(ctx, uid, 1, 10); err != nil || len(page.Items) != 1 || page.Items[0].ID != openID {
		t.Fatalf("sent book missing from shelf: %+v, %v", page, err)
	}
	w = doWithCookies(t, srv, http.MethodPost, profile+"/notifications",
		url.Values{"direct_messages": {"1"}, "new_books": {"1"}}, header, session, cookie)
	if !hasFlash(w.Result(), "profile", "ok", "whatsapp.notify_saved") {
		t.Fatalf("failed to save WhatsApp notifications: %d", w.Code)
	}
	conv, err := st.DMOpenWith(ctx, peer, uid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DMSend(ctx, conv, peer, "message text stays in EOPDS"); err != nil {
		t.Fatal(err)
	}
	if err := st.DMAddWhatsAppNotification(ctx, uid, conv, -time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE user_subscriptions SET last_notified_ms = ? WHERE kind = ?",
		time.Now().Add(-25*time.Hour).UnixMilli(), store.SubscriptionWhatsAppNewBooks); err != nil {
		t.Fatal(err)
	}
	n := len(api.texts)
	if sent := srv.sendWhatsAppNotifications(ctx, st); sent != 2 || len(api.texts) != n+2 || strings.Contains(api.texts[n], "message text stays in EOPDS") {
		t.Fatalf("unexpected deliveries: %d, %v", sent, api.texts[n:])
	}
	if sent := srv.sendWhatsAppNotifications(ctx, st); sent != 0 {
		t.Fatalf("duplicate notifications: %d", sent)
	}
	w = doWithCookies(t, srv, http.MethodPost, profile+"/unlink", nil, header, session, cookie)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("unlink: %d", w.Code)
	}
	if _, err := st.WhatsAppUser(ctx, bot, chat, lid); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("link remains after revocation: %v", err)
	}
}
