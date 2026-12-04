package wasi_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"github.com/wago-org/wasi"
)

func TestHTTPComponentsServeOverTCP(t *testing.T) {
	for _, tc := range []struct {
		name, method, body string
		wasm               []byte
		status             int
	}{
		{"preview2", http.MethodPost, "", preview2HTTP, http.StatusNoContent},
		{"preview3", http.MethodGet, "hello from Preview 3", preview3HTTP, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			handler, err := wasi.PrepareHTTPHandler(ctx, tc.wasm, wasi.CommandConfig{})
			if err != nil {
				t.Fatal(err)
			}
			defer handler.Close()

			listener, err := wasi.ListenTCP(netip.MustParseAddrPort("127.0.0.1:0"))
			if err != nil {
				t.Fatal(err)
			}
			address := listener.Addr().(*net.TCPAddr).AddrPort()
			if address.Port() == 0 || !address.Addr().IsLoopback() {
				listener.Close()
				t.Fatalf("invalid bound address: %v", address)
			}

			server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
			done := make(chan error, 1)
			go func() { done <- server.Serve(listener) }()
			defer func() {
				stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := server.Shutdown(stop); err != nil {
					t.Errorf("shutdown: %v", err)
					_ = server.Close()
				}
				select {
				case err := <-done:
					if !errors.Is(err, http.ErrServerClosed) {
						t.Errorf("Serve returned %v", err)
					}
				case <-stop.Done():
					t.Error("listener still serving after shutdown")
				}
			}()

			transport := wasi.NewHTTPTransport(func(_ context.Context, op wasi.SocketOperation, candidate netip.AddrPort) bool {
				return op == wasi.TCPConnect && candidate == address
			}, nil)
			defer transport.CloseIdleConnections()
			client := http.Client{Transport: transport}
			for range 2 {
				request, err := http.NewRequestWithContext(ctx, tc.method, "http://"+address.String()+"/", nil)
				if err != nil {
					t.Fatal(err)
				}
				response, err := client.Do(request)
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(response.Body)
				response.Body.Close()
				if err != nil || response.StatusCode != tc.status || string(body) != tc.body {
					t.Fatalf("response = %d %q (%v), want %d %q", response.StatusCode, body, err, tc.status, tc.body)
				}
			}
		})
	}
}
