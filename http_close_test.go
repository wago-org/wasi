package wasi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestHTTPHandlerCloseWaitsForInFlightRequest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started, unblock, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	finishRequest := sync.OnceFunc(func() { close(unblock) })
	defer finishRequest()
	wantErr := errors.New("release failed")
	releaseCalls := 0
	handler := &HTTPHandler{
		handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			close(started)
			<-unblock
		}),
		release: func() error {
			releaseCalls++
			return wantErr
		},
	}
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	go func() {
		handler.ServeHTTP(httptest.NewRecorder(), request)
		close(done)
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("request did not start")
	}
	closed := make(chan error, 1)
	go func() { closed <- handler.Close() }()
	for {
		handler.mu.Lock()
		closing := handler.handler == nil
		handler.mu.Unlock()
		if closing {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("handler did not begin closing")
		}
		runtime.Gosched()
	}

	rejected := httptest.NewRecorder()
	handler.ServeHTTP(rejected, request)
	if rejected.Code != http.StatusServiceUnavailable {
		t.Fatalf("request during close returned %d", rejected.Code)
	}
	select {
	case err := <-closed:
		t.Fatalf("close returned before the request finished: %v", err)
	default:
	}
	finishRequest()
	select {
	case err := <-closed:
		if !errors.Is(err, wantErr) {
			t.Fatalf("close error = %v, want %v", err, wantErr)
		}
	case <-ctx.Done():
		t.Fatal("handler did not close")
	}
	<-done
	if err := handler.Close(); !errors.Is(err, wantErr) || releaseCalls != 1 {
		t.Fatalf("repeated close returned %v after %d releases", err, releaseCalls)
	}
}
