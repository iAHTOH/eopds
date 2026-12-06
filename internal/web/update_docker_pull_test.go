package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestPullImage: образ helper'а скачивается через POST /images/create —
// Docker Engine API не тянет образ при create, поэтому без явного pull на
// хосте без образа получаем «404 No such image: docker:cli».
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

// TestPullImageError: ошибка скачивания возвращается (вызывающий её только
// логирует — образ мог уже быть локально).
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
