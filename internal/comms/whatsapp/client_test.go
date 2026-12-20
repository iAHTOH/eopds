package whatsapp

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestSessionStoreCanBeReopened(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "whatsapp")
	path := filepath.Join(dir, "session.db")
	for i := 0; i < 2; i++ {
		container, err := openSession(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		device, err := container.GetFirstDevice(t.Context())
		if err != nil || device.ID != nil {
			t.Fatalf("expected an unpaired device: %v", err)
		}
		if err := container.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for target, mask := range map[string]os.FileMode{dir: 0o700, path: 0o600} {
		st, err := os.Stat(target)
		if err != nil || st.Mode().Perm() != mask {
			t.Fatalf("wrong permissions for %s: %v %v", target, st, err)
		}
	}
}

func TestIncomingMessageFiltersGroupAndHistory(t *testing.T) {
	now := time.Now()
	j := types.NewJID("10000000000", types.DefaultUserServer)
	alt := types.NewJID("20000000000", types.HiddenUserServer)
	base := events.Message{
		Info:    types.MessageInfo{MessageSource: types.MessageSource{Chat: j, Sender: j, SenderAlt: alt}, Timestamp: now},
		Message: &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String(" /search Book ")}},
	}
	msg, ok := incomingMessage(&base, now)
	if !ok || msg.Text != "/search Book" || msg.Chat != j.String() || msg.Alternate != alt.String() {
		t.Fatalf("direct incoming message: %+v, %v", msg, ok)
	}
	for name, mutate := range map[string]func(*events.Message){
		"group":     func(msg *events.Message) { msg.Info.IsGroup = true },
		"from me":   func(msg *events.Message) { msg.Info.IsFromMe = true },
		"old":       func(msg *events.Message) { msg.Info.Timestamp = now.Add(-time.Hour) },
		"edit":      func(msg *events.Message) { msg.IsEdit = true },
		"broadcast": func(msg *events.Message) { msg.Info.Chat = types.NewJID("status", types.BroadcastServer) },
	} {
		t.Run(name, func(t *testing.T) {
			ev := base
			mutate(&ev)
			if _, ok := incomingMessage(&ev, now); ok {
				t.Fatal("unexpected message accepted")
			}
		})
	}
}
