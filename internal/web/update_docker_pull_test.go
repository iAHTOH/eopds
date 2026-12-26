package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Docker Engine не скачивает образ при создании контейнера, поэтому helper требует явного pull.
func TestPullImage(t *testing.T) {
	var gotMethod, gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotQuery = r.Method, r.URL.Path, r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{\"status\":\"Pulling from library/docker\"}\n"))
	}))
	defer srv.Close()

	c := &dockerClient{client: srv.Client(), host: srv.URL, apiVer: "1.45"}
	if err := c.pullImage(context.Background(), "docker:cli"); err != nil {
		t.Fatalf("pullImage: %v", err)
	}
	if gotMethod != http.MethodPost {
		t.Errorf("метод: %s, ожидался POST", gotMethod)
	}
	if gotPath != "/v1.45/images/create" {
		t.Errorf("путь: %s, ожидался /v1.45/images/create", gotPath)
	}
	if !strings.Contains(gotQuery, "fromImage=docker") ||
		!strings.Contains(gotQuery, "cli") {
		t.Errorf("query: %s, ожидался fromImage=docker:cli", gotQuery)
	}
}

// Неудачный pull возвращает ошибку, а вызывающий код может использовать локальный образ.
func TestPullImageError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"no such image"}`, http.StatusNotFound)
	}))
	defer srv.Close()

	c := &dockerClient{client: srv.Client(), host: srv.URL, apiVer: "1.45"}
	if err := c.pullImage(context.Background(), "docker:cli"); err == nil {
		t.Fatal("ожидалась ошибка при 404")
	}
}

// 200 OK с JSON-кадром ошибки в потоке — это ошибка pull, а не успех.
func TestPullImageStreamJSONError(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "errorDetail.message",
			body: "{\"status\":\"Pulling\"}\n{\"errorDetail\":{\"message\":\"manifest unknown\"},\"error\":\"manifest unknown\"}\n",
			want: "manifest unknown",
		},
		{
			name: "error only",
			body: "{\"error\":\"toomanyrequests: rate limit\"}\n",
			want: "toomanyrequests",
		},
		{
			name: "errorDetail string",
			body: "{\"errorDetail\":\"denied: access forbidden\"}\n",
			want: "denied",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			c := &dockerClient{client: srv.Client(), host: srv.URL, apiVer: "1.45"}
			err := c.pullImage(context.Background(), "docker:cli")
			if err == nil {
				t.Fatal("ошибка в JSON-потоке pull должна возвращать ошибку")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ошибка %q не содержит %q", err, tc.want)
			}
		})
	}
}

// Оборванный поток (незакрытый JSON) не должен считаться успешным pull.
func TestPullImageTruncatedStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{\"status\":\"Downloading\"}\n{\"status\":"))
	}))
	defer srv.Close()
	c := &dockerClient{client: srv.Client(), host: srv.URL, apiVer: "1.45"}
	err := c.pullImage(context.Background(), "docker:cli")
	if err == nil {
		t.Fatal("оборванный JSON-поток pull должен возвращать ошибку")
	}
	if !errors.Is(err, context.Canceled) && !strings.Contains(err.Error(), "чтение ответа") {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
}

// Пустой 200-ответ без единого кадра — тоже не подтверждение успеха.
func TestPullImageEmptyResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	c := &dockerClient{client: srv.Client(), host: srv.URL, apiVer: "1.45"}
	if err := c.pullImage(context.Background(), "docker:cli"); err == nil {
		t.Fatal("пустой ответ pull должен возвращать ошибку")
	}
}
