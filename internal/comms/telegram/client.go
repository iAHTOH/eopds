// Package telegram implements the Bot API calls used by EOPDS.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"time"
)

const MaxDocumentSize = 50 << 20

var ErrDocumentTooLarge = errors.New("telegram: document exceeds upload limit")

type Client struct {
	endpoint string
	http     *http.Client
}

func New(token string) *Client {
	return &Client{
		endpoint: "https://api.telegram.org/bot" + token + "/",
		http: &http.Client{
			Timeout:       2 * time.Minute,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// APIError carries diagnostic codes without reflecting upstream input or the token.
type APIError struct {
	Method     string
	Code       int
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	return fmt.Sprintf("telegram %s: API error %d", e.Method, e.Code)
}

type User struct {
	ID           int64  `json:"id"`
	LanguageCode string `json:"language_code"`
}

type Chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type Message struct {
	From *User  `json:"from"`
	Chat Chat   `json:"chat"`
	Text string `json:"text"`
}

type Callback struct {
	ID      string   `json:"id"`
	From    User     `json:"from"`
	Message *Message `json:"message"`
	Data    string   `json:"data"`
}

type Update struct {
	ID       int64     `json:"update_id"`
	Message  *Message  `json:"message"`
	Callback *Callback `json:"callback_query"`
}

type Button struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
}

func (c *Client) Username(ctx context.Context) (string, error) {
	var user struct {
		Username string `json:"username"`
	}
	err := c.json(ctx, "getMe", struct{}{}, &user)
	return user.Username, err
}

func (c *Client) Updates(ctx context.Context, offset int64) ([]Update, error) {
	var updates []Update
	err := c.json(ctx, "getUpdates", map[string]any{
		"offset": offset, "timeout": 25, "limit": 20,
		"allowed_updates": []string{"message", "callback_query"},
	}, &updates)
	return updates, err
}

func (c *Client) SendMessage(ctx context.Context, chatID int64, text string, buttons []Button) error {
	body := map[string]any{"chat_id": chatID, "text": text}
	if len(buttons) > 0 {
		rows := make([][]Button, 0, len(buttons))
		for _, button := range buttons {
			rows = append(rows, []Button{button})
		}
		body["reply_markup"] = map[string]any{"inline_keyboard": rows}
	}
	return c.json(ctx, "sendMessage", body, nil)
}

func (c *Client) AnswerCallback(ctx context.Context, id string) error {
	return c.json(ctx, "answerCallbackQuery", map[string]string{"callback_query_id": id}, nil)
}

// SendDocument streams the book between the multipart header and trailer.
func (c *Client) SendDocument(ctx context.Context, chatID int64, name string, file io.Reader, size int64) error {
	if size > MaxDocumentSize {
		return ErrDocumentTooLarge
	}

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.WriteField("chat_id", strconv.FormatInt(chatID, 10)); err != nil {
		return err
	}
	if _, err := writer.CreateFormFile("document", name); err != nil {
		return err
	}
	head := bytes.Clone(buf.Bytes())
	buf.Reset()
	if err := writer.Close(); err != nil {
		return err
	}
	tail := buf.Bytes()
	file = http.MaxBytesReader(nil, io.NopCloser(file), MaxDocumentSize)
	body := io.MultiReader(bytes.NewReader(head), file, bytes.NewReader(tail))
	length := int64(-1)
	if size >= 0 {
		length = size + int64(len(head)+len(tail))
	}
	err := c.post(ctx, "sendDocument", writer.FormDataContentType(), body, length, nil)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Code == http.StatusRequestEntityTooLarge {
		return ErrDocumentTooLarge
	}
	return err
}

func (c *Client) json(ctx context.Context, method string, body any, result any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return c.post(ctx, method, "application/json", bytes.NewReader(b), int64(len(b)), result)
}

func (c *Client) post(ctx context.Context, method, contentType string, body io.Reader, length int64, result any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+method, body)
	if err != nil {
		return fmt.Errorf("telegram %s: invalid request", method)
	}
	req.Header.Set("Content-Type", contentType)
	req.ContentLength = length
	res, err := c.http.Do(req)
	if err != nil {
		var limitError *http.MaxBytesError
		if errors.As(err, &limitError) {
			return ErrDocumentTooLarge
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// http.Client errors can include the request URL, which contains the token.
		return fmt.Errorf("telegram %s: request failed", method)
	}
	defer res.Body.Close()

	var envelope struct {
		OK         bool            `json:"ok"`
		Result     json.RawMessage `json:"result"`
		ErrorCode  int             `json:"error_code"`
		Parameters struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	decodeErr := json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&envelope)
	if res.StatusCode != http.StatusOK || envelope.ErrorCode != 0 {
		code := envelope.ErrorCode
		if code == 0 {
			code = res.StatusCode
		}
		return &APIError{Method: method, Code: code, RetryAfter: time.Duration(envelope.Parameters.RetryAfter) * time.Second}
	}
	if decodeErr != nil || !envelope.OK {
		return fmt.Errorf("telegram %s: invalid response", method)
	}
	if result != nil && json.Unmarshal(envelope.Result, result) != nil {
		return fmt.Errorf("telegram %s: invalid result", method)
	}
	return nil
}
