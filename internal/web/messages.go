package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/iAHTOH/eopds/internal/store"
)

// Личные сообщения: список диалогов, переписка, отправка, опрос новых.
//
// Страницы:
//   GET  /messages                  — список диалогов (+ выбор получателя);
//   GET  /messages/{id}             — переписка с собеседником;
//   POST /messages/new              — начать диалог (peer=<id>);
//   POST /messages/{id}/send        — отправить сообщение (body);
//   POST /messages/{id}/read        — отметить прочитанным (upto=<id>);
//   POST /messages/{id}/hide        — удалить диалог у себя;
//   POST /messages/{id}/mute        — вкл/выкл письма о диалоге (mute=1|0);
//   GET  /messages/{id}/poll        — JSON: новые сообщения после ?after=<id>.
//
// Уведомление по e-mail не уходит на каждое сообщение: DMSend планирует
// запись в dm_notifications с задержкой, а фоновая задача (maintenance)
// отправляет одно письмо на диалог (см. admin/notify.go).

const (
	// dmPollAfterBurst — сколько ждать перед «догоняющим» опросом после
	// серии правок, чтобы не терять сообщения при переключении вкладок.
	dmNotifyDelay = 3 * time.Minute
	// dmMessagesLimit — сколько последних сообщений показывает переписка.
	dmMessagesLimit = 200
)

// dmData наполняет data общими полями страниц ЛС.
func (s *Server) dmData(r *http.Request, data map[string]any) {
	data["Nav"] = "messages"
	data["LibSection"] = "messages"
	u := currentUser(r)
	if u == nil {
		return
	}
	if st := s.getStore(); st != nil {
		if n, err := st.DMUnreadCount(r.Context(), u.ID); err == nil {
			data["DMUnread"] = n
		}
	}
	data["MessagesSection"] = true
	data["MessageMaxLen"] = store.DMMessageMaxLen
}

// handleMessagesList показывает список диалогов (GET /messages).
func (s *Server) handleMessagesList(w http.ResponseWriter, r *http.Request) {
	if !s.requireInstalled(w, r) {
		return
	}
	data := s.baseData(r)
	s.dmData(r, data)
	tr := s.tr(r)
	if k := takeFlash(w, r, "msg", "ok"); k != "" {
		data["FlashOK"] = tr(k)
	}
	if k := takeFlash(w, r, "msg", "err"); k != "" {
		data["FlashErr"] = tr(k)
	}
	st := s.getStore()
	u := currentUser(r)
	if st == nil || u == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	convs, err := st.DMListConversations(r.Context(), u.ID)
	if err != nil {
		s.log.Warn("messages: list", "err", err)
	}
	data["Conversations"] = convs
	// Список собеседников для «написать сообщение»: остальные пользователи,
	// отсортированные по имени.
	data["Peers"] = s.dmPeers(r.Context(), u)
	s.render(w, r, "messages", data)
}

// dmPeers возвращает возможных собеседников (все остальные активные пользователи).
func (s *Server) dmPeers(ctx context.Context, u *store.User) []store.User {
	st := s.getStore()
	if st == nil {
		return nil
	}
	users, err := st.ListUsers(ctx)
	if err != nil {
		s.log.Warn("messages: peers", "err", err)
		return nil
	}
	out := make([]store.User, 0, len(users))
	for _, p := range users {
		if p.ID == u.ID || !p.IsActive {
			continue
		}
		out = append(out, p)
	}
	return out
}

// handleMessageThread показывает переписку (GET /messages/{id}).
func (s *Server) handleMessageThread(w http.ResponseWriter, r *http.Request) {
	if !s.requireInstalled(w, r) {
		return
	}
	st := s.getStore()
	u := currentUser(r)
	if st == nil || u == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	convID := atoi64(r.PathValue("id"))
	conv, err := st.DMConversationInfo(r.Context(), convID, u.ID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	data := s.baseData(r)
	s.dmData(r, data)
	tr := s.tr(r)
	if k := takeFlash(w, r, "msg", "ok"); k != "" {
		data["FlashOK"] = tr(k)
	}
	if k := takeFlash(w, r, "msg", "err"); k != "" {
		data["FlashErr"] = tr(k)
	}
	data["Conv"] = conv
	msgs, err := st.DMMessages(r.Context(), convID, u.ID, 0, dmMessagesLimit)
	if err != nil {
		s.log.Warn("messages: messages", "err", err)
	}
	data["Messages"] = msgs
	// Открытие переписки = прочтение всех сообщений.
	if err := st.DMMarkRead(r.Context(), convID, u.ID, 0); err != nil {
		s.log.Warn("messages: mark read", "err", err)
	}
	if len(msgs) > 0 {
		data["LastID"] = msgs[len(msgs)-1].ID
	} else {
		data["LastID"] = 0
	}
	// Собеседник для ссылки «профиль» и подсказки в шапке.
	data["Peer"] = &store.User{ID: conv.PeerID, DisplayName: conv.PeerName}
	s.render(w, r, "message_thread", data)
}

// handleMessageNew открывает диалог с выбранным собеседником (POST /messages/new).
func (s *Server) handleMessageNew(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	u := currentUser(r)
	if st == nil || u == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	peerID := atoi64(strings.TrimSpace(r.PostFormValue("peer")))
	peer, err := st.GetUserByID(r.Context(), peerID)
	if err != nil || !peer.IsActive {
		s.flash(w, r, "msg", "err", "messages.err_peer")
		s.redirect(w, r, "/messages")
		return
	}
	if peer.ID == u.ID {
		s.flash(w, r, "msg", "err", "messages.err_peer")
		s.redirect(w, r, "/messages")
		return
	}
	convID, err := st.DMOpenWith(r.Context(), u.ID, peer.ID)
	if err != nil {
		s.log.Warn("messages: open", "err", err)
		s.flash(w, r, "msg", "err", "messages.err_open")
		s.redirect(w, r, "/messages")
		return
	}
	s.redirect(w, r, fmt.Sprintf("/messages/%d", convID))
}

// handleMessageSend отправляет сообщение (POST /messages/{id}/send).
func (s *Server) handleMessageSend(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	u := currentUser(r)
	if st == nil || u == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	convID := atoi64(r.PathValue("id"))
	back := fmt.Sprintf("/messages/%d#bottom", convID)
	body := r.PostFormValue("body")
	if strings.TrimSpace(body) == "" {
		s.flash(w, r, "msg", "err", "messages.err_empty")
		s.redirect(w, r, back)
		return
	}
	if _, err := st.DMSend(r.Context(), convID, u.ID, body); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		s.log.Warn("messages: send", "err", err)
		s.flash(w, r, "msg", "err", "messages.err_send")
		s.redirect(w, r, back)
		return
	}
	// Планируем уведомление собеседнику — одно на диалог и канал.
	conv, err := st.DMConversationInfo(r.Context(), convID, u.ID)
	if err == nil && conv.PeerID > 0 {
		if err := st.DMAddNotification(r.Context(), conv.PeerID, convID, dmNotifyDelay); err != nil {
			s.log.Warn("messages: notify plan", "err", err)
		}
		if err := st.DMAddTelegramNotification(r.Context(), conv.PeerID, convID, dmNotifyDelay); err != nil {
			s.log.Warn("messages: Telegram notification plan", "err", err)
		}
		if err := st.DMAddWhatsAppNotification(r.Context(), conv.PeerID, convID, dmNotifyDelay); err != nil {
			s.log.Warn("messages: WhatsApp notification plan", "err", err)
		}
	}
	s.redirect(w, r, back)
}

// handleMessageRead отмечает прочитанным (POST /messages/{id}/read).
func (s *Server) handleMessageRead(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	u := currentUser(r)
	if st == nil || u == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	_ = r.ParseForm()
	convID := atoi64(r.PathValue("id"))
	if err := st.DMMarkRead(r.Context(), convID, u.ID, atoi64(r.PostFormValue("upto"))); err != nil {
		s.log.Warn("messages: read", "err", err)
	}
	if r.PostFormValue("ajax") == "1" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.redirect(w, r, fmt.Sprintf("/messages/%d", convID))
}

// handleMessageHide скрывает диалог у пользователя (POST /messages/{id}/hide).
func (s *Server) handleMessageHide(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	u := currentUser(r)
	if st == nil || u == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	convID := atoi64(r.PathValue("id"))
	if err := st.DMHide(r.Context(), convID, u.ID); err != nil {
		s.log.Warn("messages: hide", "err", err)
	}
	s.flash(w, r, "msg", "ok", "messages.ok_hidden")
	s.redirect(w, r, "/messages")
}

// handleMessageMute включает/выключает письма о диалоге (POST /messages/{id}/mute).
func (s *Server) handleMessageMute(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	u := currentUser(r)
	if st == nil || u == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	_ = r.ParseForm()
	convID := atoi64(r.PathValue("id"))
	mute := r.PostFormValue("mute") == "1"
	if err := st.DMSetMuteEmail(r.Context(), convID, u.ID, mute); err != nil {
		s.log.Warn("messages: mute", "err", err)
	}
	if mute {
		s.flash(w, r, "msg", "ok", "messages.ok_muted")
	} else {
		s.flash(w, r, "msg", "ok", "messages.ok_unmuted")
	}
	s.redirect(w, r, fmt.Sprintf("/messages/%d", convID))
}

// dmPollMessage — сообщение в JSON-ответе опроса.
type dmPollMessage struct {
	ID         int64  `json:"id"`
	Body       string `json:"body"`
	CreatedAt  string `json:"created_at"`
	SenderID   int64  `json:"sender_id"`
	SenderName string `json:"sender_name"`
	Mine       bool   `json:"mine"`
}

// handleMessagePoll отдаёт новые сообщения в JSON (GET /messages/{id}/poll?after=N).
// Используется страницей переписки для «живого» обновления без перезагрузки.
func (s *Server) handleMessagePoll(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	u := currentUser(r)
	if st == nil || u == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	convID := atoi64(r.PathValue("id"))
	after := atoi64(r.URL.Query().Get("after"))
	msgs, err := st.DMMessages(r.Context(), convID, u.ID, after, dmMessagesLimit)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		s.log.Warn("messages: poll", "err", err)
		http.Error(w, "poll failed", http.StatusInternalServerError)
		return
	}
	out := make([]dmPollMessage, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, dmPollMessage{
			ID: m.ID, Body: m.Body, CreatedAt: m.CreatedAt,
			SenderID: m.SenderID, SenderName: m.SenderName, Mine: m.Mine,
		})
	}
	// Пока страница открыта — сообщения считаются прочитанными.
	if len(out) > 0 {
		if err := st.DMMarkRead(r.Context(), convID, u.ID, 0); err != nil {
			s.log.Warn("messages: poll mark read", "err", err)
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"items": out})
}

// sendDMNotifications отправляет накопившиеся письма о непрочитанных ЛС.
