// Package whatsapp connects an EOPDS companion device through whatsmeow.
package whatsapp

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite"
)

const MaxDocumentSize = 50 << 20

var (
	ErrOffline          = errors.New("whatsapp: bot disconnected")
	ErrDocumentTooLarge = errors.New("whatsapp: document exceeds upload limit")
	phoneNumber         = regexp.MustCompile(`^[1-9][0-9]{5,14}$`)
)

type Status struct {
	State    string `json:"state"`
	Number   string `json:"number,omitempty"`
	QR       string `json:"-"`
	Revision int64  `json:"revision,omitempty"`
}

type Message struct {
	Bot, Chat, Sender, Alternate, Text string
}

type Client struct {
	dbPath  string
	log     *slog.Logger
	handle  func(context.Context, Message)
	actions sync.Mutex
	mu      sync.Mutex
	parent  context.Context
	active  *session
	status  Status
}

type session struct {
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}
	client     *whatsmeow.Client // guarded by Client.mu
	registered bool              // guarded by Client.mu
}

func New(configDir string, log *slog.Logger, handle func(context.Context, Message)) *Client {
	return &Client{dbPath: filepath.Join(configDir, "whatsapp", "session.db"), log: log, handle: handle,
		status: Status{State: "off"}}
}

func (c *Client) Start(ctx context.Context) {
	c.actions.Lock()
	defer c.actions.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.parent = ctx
	if _, err := os.Stat(c.dbPath); err == nil && c.active == nil {
		c.startLocked(false)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		c.status = Status{State: "error"}
		c.log.Warn("whatsapp: session directory is inaccessible")
	}
}

func (c *Client) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

func (c *Client) Pair() error {
	c.actions.Lock()
	defer c.actions.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.parent == nil || c.parent.Err() != nil {
		return ErrOffline
	}
	if c.active == nil {
		c.startLocked(true)
	}
	return nil
}

func (c *Client) startLocked(pair bool) {
	ctx, cancel := context.WithCancel(c.parent)
	s := &session{ctx: ctx, cancel: cancel, done: make(chan struct{})}
	c.active, c.status = s, Status{State: "connecting"}
	go c.run(s, pair)
}

func (c *Client) Stop() {
	c.actions.Lock()
	defer c.actions.Unlock()
	c.mu.Lock()
	s := c.active
	c.parent = nil
	c.mu.Unlock()
	if s != nil {
		s.cancel()
		<-s.done
	}
}

func (c *Client) Logout(ctx context.Context) error {
	c.actions.Lock()
	defer c.actions.Unlock()
	c.mu.Lock()
	s := c.active
	if s == nil {
		c.mu.Unlock()
		return nil
	}
	api, registered := s.client, s.registered
	c.mu.Unlock()
	if registered {
		if api == nil || api.Logout(ctx) != nil {
			return errors.New("whatsapp: could not unlink device")
		}
	}
	s.cancel()
	<-s.done
	c.mu.Lock()
	c.status = Status{State: "off"}
	c.mu.Unlock()
	return nil
}

func openSession(ctx context.Context, path string) (*sqlstore.Container, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: url.Values{
		"_pragma": {"foreign_keys(1)", "busy_timeout(5000)", "journal_mode(WAL)"},
	}.Encode()}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	container := sqlstore.NewWithDB(db, "sqlite3", nil)
	if err := container.Upgrade(ctx); err != nil {
		_ = container.Close()
		return nil, err
	}
	return container, nil
}

func (c *Client) run(s *session, pair bool) {
	defer close(s.done)
	defer s.cancel()
	defer func() {
		c.mu.Lock()
		c.active = nil
		if c.status.State != "error" {
			c.status = Status{State: "off"}
		}
		c.mu.Unlock()
	}()
	container, err := openSession(s.ctx, c.dbPath)
	if err != nil {
		c.fail(s, "session storage could not be opened")
		return
	}
	defer container.Close()
	device, err := container.GetFirstDevice(s.ctx)
	if err != nil {
		c.fail(s, "session could not be read")
		return
	}
	if device.ID == nil && !pair {
		return
	}
	api := whatsmeow.NewClient(device, nil)
	api.InitialAutoReconnect = device.ID != nil
	defer api.Disconnect()
	c.mu.Lock()
	s.client, s.registered = api, device.ID != nil
	c.mu.Unlock()
	var qr <-chan whatsmeow.QRChannelItem
	var timeout <-chan time.Time
	if device.ID == nil {
		qr, err = api.GetQRChannel(s.ctx)
		if err != nil {
			c.fail(s, "QR setup failed")
			return
		}
		pairTimer := time.NewTimer(4 * time.Minute)
		defer pairTimer.Stop()
		timeout = pairTimer.C
	}
	messages := make(chan Message, 32)
	api.AddEventHandler(func(event any) { c.handleEvent(s, api, messages, event) })
	if err := api.ConnectContext(s.ctx); err != nil {
		c.fail(s, "WhatsApp connection failed")
		return
	}
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-timeout:
			c.fail(s, "pairing expired")
			return
		case item, ok := <-qr:
			if !ok {
				qr = nil
				continue
			}
			switch item.Event {
			case "code":
				c.setStatus(s, Status{State: "qr", QR: item.Code, Revision: time.Now().UnixMilli()})
			case "success":
				timeout = nil
				c.mu.Lock()
				s.registered = true
				if c.status.State == "qr" {
					c.status = Status{State: "connecting"}
				}
				c.mu.Unlock()
			default:
				c.fail(s, "pairing failed or expired")
				return
			}
		case msg := <-messages:
			if msg.Alternate == "" {
				jid, _ := types.ParseJID(msg.Sender)
				var alt types.JID
				if jid.Server == types.HiddenUserServer {
					alt, _ = api.Store.LIDs.GetPNForLID(s.ctx, jid)
				} else {
					alt, _ = api.Store.LIDs.GetLIDForPN(s.ctx, jid)
				}
				if direct(alt) {
					msg.Alternate = alt.ToNonAD().String()
				}
			}
			if msg.Bot != "" && s.ctx.Err() == nil && (msg.Chat == msg.Sender || msg.Chat == msg.Alternate) {
				c.handle(s.ctx, msg)
			}
		}
	}
}

func (c *Client) fail(s *session, message string) {
	if s.ctx.Err() == nil {
		c.log.Warn("whatsapp: " + message)
		c.setStatus(s, Status{State: "error"})
	}
}

func (c *Client) setStatus(s *session, status Status) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.active == s && s.ctx.Err() == nil {
		c.status = status
	}
}

func (c *Client) handleEvent(s *session, api *whatsmeow.Client, messages chan<- Message, event any) {
	switch ev := event.(type) {
	case *events.Connected:
		jid := api.Store.GetJID().ToNonAD()
		if jid.Server == types.HiddenUserServer {
			jid, _ = api.Store.LIDs.GetPNForLID(s.ctx, jid)
		}
		if jid.Server != types.DefaultUserServer || !phoneNumber.MatchString(jid.User) {
			c.fail(s, "bot phone number could not be identified")
			s.cancel()
			return
		}
		c.mu.Lock()
		if c.active == s && s.ctx.Err() == nil {
			s.registered = true
			c.status = Status{State: "connected", Number: jid.User}
		}
		c.mu.Unlock()
	case *events.PairSuccess:
		c.mu.Lock()
		if c.active == s && s.ctx.Err() == nil {
			s.registered = true
			c.status = Status{State: "connecting"}
		}
		c.mu.Unlock()
	case *events.Disconnected:
		c.setStatus(s, Status{State: "connecting"})
	case *events.LoggedOut:
		s.cancel()
	case *events.StreamReplaced, *events.ClientOutdated, *events.ConnectFailure, *events.TemporaryBan:
		c.fail(s, "device connection was rejected")
		s.cancel()
	case *events.Message:
		msg, ok := incomingMessage(ev, time.Now())
		if !ok {
			return
		}
		msg.Bot = c.Status().Number
		select {
		case messages <- msg:
		default:
			c.log.Warn("whatsapp: incoming message queue is full")
		}
	}
}

func incomingMessage(ev *events.Message, now time.Time) (Message, bool) {
	i := ev.Info
	if i.IsFromMe || i.IsGroup || i.IsIncomingBroadcast() || ev.SourceWebMsg != nil || ev.IsEdit ||
		i.Timestamp.Before(now.Add(-10*time.Minute)) || !direct(i.Chat) || !direct(i.Sender) {
		return Message{}, false
	}
	text := strings.TrimSpace(ev.Message.GetConversation())
	if text == "" {
		text = strings.TrimSpace(ev.Message.GetExtendedTextMessage().GetText())
	}
	if text == "" || len(text) > 1024 {
		return Message{}, false
	}
	msg := Message{Chat: i.Chat.ToNonAD().String(), Sender: i.Sender.ToNonAD().String(), Text: text}
	if alt := i.SenderAlt.ToNonAD(); direct(alt) && alt.Server != i.Sender.Server {
		msg.Alternate = alt.String()
	}
	return msg, true
}

func direct(jid types.JID) bool {
	return jid.User != "" && (jid.Server == types.DefaultUserServer || jid.Server == types.HiddenUserServer)
}

func (c *Client) withChat(ctx context.Context, bot, chat string, send func(context.Context, *whatsmeow.Client, types.JID) error) error {
	jid, err := types.ParseJID(chat)
	if err != nil || !direct(jid) {
		return ErrOffline
	}
	c.mu.Lock()
	s, status := c.active, c.status
	if s == nil || status.State != "connected" || status.Number != bot {
		c.mu.Unlock()
		return ErrOffline
	}
	api, live := s.client, s.ctx
	c.mu.Unlock()
	if live.Err() != nil {
		return ErrOffline
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(live, cancel)
	defer stop()
	return send(ctx, api, jid.ToNonAD())
}

func (c *Client) SendText(ctx context.Context, bot, chat, text string) error {
	return c.withChat(ctx, bot, chat, func(ctx context.Context, api *whatsmeow.Client, jid types.JID) error {
		if _, err := api.SendMessage(ctx, jid, &waE2E.Message{Conversation: proto.String(text)}); err != nil {
			return errors.New("whatsapp: message could not be sent")
		}
		return nil
	})
}

func (c *Client) SendDocument(ctx context.Context, bot, chat, name, mime string, file io.Reader, size int64) error {
	if size > MaxDocumentSize {
		return ErrDocumentTooLarge
	}
	return c.withChat(ctx, bot, chat, func(ctx context.Context, api *whatsmeow.Client, jid types.JID) error {
		tmp, err := os.CreateTemp(filepath.Dir(c.dbPath), "upload-*")
		if err != nil {
			return errors.New("whatsapp: cannot prepare document")
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		bounded := http.MaxBytesReader(nil, io.NopCloser(file), MaxDocumentSize)
		upload, err := api.UploadReader(ctx, bounded, tmp, whatsmeow.MediaDocument)
		if err != nil {
			var limit *http.MaxBytesError
			if errors.As(err, &limit) {
				return ErrDocumentTooLarge
			}
			return errors.New("whatsapp: document could not be uploaded")
		}
		_, err = api.SendMessage(ctx, jid, &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{
			URL: proto.String(upload.URL), DirectPath: proto.String(upload.DirectPath), MediaKey: upload.MediaKey,
			FileEncSHA256: upload.FileEncSHA256, FileSHA256: upload.FileSHA256, FileLength: proto.Uint64(upload.FileLength),
			FileName: proto.String(name), Mimetype: proto.String(mime),
		}})
		if err != nil {
			return errors.New("whatsapp: document could not be sent")
		}
		return nil
	})
}
