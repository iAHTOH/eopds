package telegram

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBotAPI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/bot-fixture/getMe":
			_, _ = io.WriteString(w, `{"ok":true,"result":{"username":"eopds_fixture_bot"}}`)
		case "/bot-fixture/getUpdates":
			var body struct {
				Offset  int64 `json:"offset"`
				Timeout int   `json:"timeout"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Offset != 9 || body.Timeout <= 0 {
				t.Errorf("poll input %+v, %v", body, err)
			}
			_, _ = io.WriteString(w, `{"ok":true,"result":[{"update_id":9,"message":{"from":{"id":4000000001},"chat":{"id":4000000001,"type":"private"},"text":"книга"}}]}`)
		case "/bot-fixture/sendDocument":
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data;") || r.ContentLength <= 3 {
				t.Errorf("multipart headers: %v, length %d", r.Header, r.ContentLength)
			}
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("decode document: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			file, header, err := r.FormFile("document")
			if err != nil {
				t.Errorf("missing file: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			defer file.Close()
			data, err := io.ReadAll(file)
			if err != nil || string(data) != "fb2" || header.Filename != "Книга.fb2" || r.FormValue("chat_id") != "4000000001" {
				t.Errorf("document: %q, %q, %v", header.Filename, data, err)
			}
			_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":1}}`)
		default:
			t.Errorf("unexpected method %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	client := &Client{endpoint: server.URL + "/bot-fixture/", http: server.Client()}
	ctx := t.Context()
	name, err := client.Username(ctx)
	if err != nil || name != "eopds_fixture_bot" {
		t.Fatalf("username = %q, %v", name, err)
	}
	updates, err := client.Updates(ctx, 9)
	if err != nil || len(updates) != 1 || updates[0].Message == nil || updates[0].Message.From.ID != 4_000_000_001 {
		t.Fatalf("updates = %+v, %v", updates, err)
	}
	if err := client.SendDocument(ctx, 4_000_000_001, "Книга.fb2", strings.NewReader("fb2"), 3); err != nil {
		t.Fatal(err)
	}
	if err := client.SendDocument(ctx, 1, "too-large.fb2", strings.NewReader(""), MaxDocumentSize+1); !errors.Is(err, ErrDocumentTooLarge) {
		t.Fatalf("oversized document = %v", err)
	}
}

func TestBotAPIErrorDoesNotExposeToken(t *testing.T) {
	const dummyToken = "synthetic-token-for-test"
	client := New(dummyToken)
	client.http.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("connection failed for " + r.URL.String())
	})
	_, err := client.Username(t.Context())
	if err == nil || strings.Contains(err.Error(), dummyToken) {
		t.Fatalf("transport error exposes URL: %v", err)
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
