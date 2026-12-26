package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/platform/config"
)

// Порядок остановки: отмена контекста -> параллельно Shutdown HTTP и
// ожидание фоновых воркеров -> и только в конце закрытие БД.
func TestShutdownAppOrder(t *testing.T) {
	var mu sync.Mutex
	var events []string
	record := func(event string) {
		mu.Lock()
		events = append(events, event)
		mu.Unlock()
	}

	canceled := make(chan struct{})
	httpStarted := make(chan struct{})
	releaseHTTP := make(chan struct{})
	bgStarted := make(chan struct{})
	releaseBG := make(chan struct{})
	closed := make(chan struct{})

	hooks := shutdownHooks{
		cancel: func() {
			record("cancel")
			close(canceled)
		},
		httpShutdown: func(context.Context) error {
			record("http_start")
			close(httpStarted)
			<-releaseHTTP
			record("http_done")
			return nil
		},
		stopWorkers: func() { record("stop_workers") },
		waitBackground: func() error {
			record("bg_start")
			close(bgStarted)
			<-releaseBG
			record("bg_done")
			return nil
		},
		closeStore: func() error {
			record("close_store")
			close(closed)
			return nil
		},
	}

	done := make(chan error, 1)
	go func() {
		done <- shutdownApp(hooks, 5*time.Second, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()

	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("cancel не вызван")
	}
	select {
	case <-httpStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("HTTP Shutdown не запущен")
	}
	select {
	case <-bgStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("ожидание фоновых задач не запущено")
	}

	// HTTP завершился, но фон ещё работает: БД закрывать нельзя.
	close(releaseHTTP)
	select {
	case <-closed:
		t.Fatal("БД закрыта до завершения фоновых задач")
	case <-time.After(50 * time.Millisecond):
	}

	close(releaseBG)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdownApp: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("shutdownApp не завершился")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) == 0 || events[0] != "cancel" {
		t.Fatalf("первым действием должна быть отмена контекста: %v", events)
	}
	if events[len(events)-1] != "close_store" {
		t.Fatalf("закрытие БД должно быть последним действием: %v", events)
	}
	pos := func(name string) int {
		for i, e := range events {
			if e == name {
				return i
			}
		}
		return -1
	}
	if !(pos("cancel") < pos("stop_workers") &&
		pos("stop_workers") < pos("bg_start") &&
		pos("bg_start") < pos("bg_done") &&
		pos("bg_done") < pos("close_store") &&
		pos("http_done") < pos("close_store")) {
		t.Fatalf("нарушен порядок остановки: %v", events)
	}
}

// При таймауте HTTP Shutdown сервер принудительно закрывается, но БД всё
// равно закрывается только после фоновых задач.
func TestShutdownAppClosesHTTPOnTimeout(t *testing.T) {
	var mu sync.Mutex
	var closedHTTP bool
	var order []string
	record := func(e string) {
		mu.Lock()
		order = append(order, e)
		mu.Unlock()
	}
	closedStore := make(chan struct{})
	hooks := shutdownHooks{
		cancel: func() { record("cancel") },
		httpShutdown: func(ctx context.Context) error {
			record("http_shutdown")
			<-ctx.Done()
			return ctx.Err()
		},
		httpClose: func() error {
			mu.Lock()
			closedHTTP = true
			mu.Unlock()
			record("http_close")
			return nil
		},
		waitBackground: func() error {
			record("bg_done")
			return nil
		},
		closeStore: func() error {
			record("close_store")
			close(closedStore)
			return nil
		},
	}
	err := shutdownApp(hooks, 30*time.Millisecond, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err == nil {
		t.Fatal("ожидалась ошибка таймаута HTTP Shutdown")
	}
	mu.Lock()
	defer mu.Unlock()
	if !closedHTTP {
		t.Fatal("httpSrv.Close не вызван при ошибке Shutdown")
	}
	if order[len(order)-1] != "close_store" {
		t.Fatalf("БД должна закрываться последней: %v", order)
	}
}

// В production заданы все основные HTTP-таймауты; WriteTimeout достаточно
// велик для длительных скачиваний и конвертаций.
func TestNewHTTPServerTimeouts(t *testing.T) {
	srv := newHTTPServer(config.Config{Addr: ":0"}, http.NotFoundHandler())
	if srv.ReadHeaderTimeout <= 0 || srv.ReadTimeout <= 0 ||
		srv.IdleTimeout <= 0 || srv.MaxHeaderBytes <= 0 {
		t.Fatalf("неполные таймауты HTTP-сервера: %+v", srv)
	}
	if srv.WriteTimeout < 5*time.Minute {
		t.Fatalf("WriteTimeout=%s слишком мал для длительных скачиваний/конвертаций", srv.WriteTimeout)
	}
	demo := newHTTPServer(config.Config{Addr: ":0", DemoMode: true}, http.NotFoundHandler())
	if demo.WriteTimeout != 30*time.Second || demo.MaxHeaderBytes != 16<<10 {
		t.Fatalf("демо-таймауты изменились: %+v", demo)
	}
}
