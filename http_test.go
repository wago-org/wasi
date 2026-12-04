package wasi_test

import (
	"bufio"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"testing"
	"time"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi"
	"github.com/wago-org/wasi/internal/socketnet"
	"github.com/wago-org/wasi/p2"
)

//go:embed p2/testdata/http_server.wasm
var preview2HTTP []byte

//go:embed p3/testdata/http_server.wasm
var preview3HTTP []byte

func TestHTTPHandlerServesBothPreviewsAndCloses(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	components, err := component.NewRuntime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer components.Close()

	constructors := []struct {
		name string
		new  func([]byte) (*wasi.HTTPHandler, error)
	}{
		{"shared", func(wasm []byte) (*wasi.HTTPHandler, error) {
			return wasi.NewHTTPHandler(components, wasm, wasi.CommandConfig{})
		}},
		{"prepared", func(wasm []byte) (*wasi.HTTPHandler, error) {
			return wasi.PrepareHTTPHandler(ctx, wasm, wasi.CommandConfig{})
		}},
	}
	for _, tc := range []struct {
		name, method, body string
		wasm               []byte
		status             int
	}{
		{"preview2", "POST", "", preview2HTTP, 204},
		{"preview3", "GET", "hello from Preview 3", preview3HTTP, 200},
	} {
		for _, constructor := range constructors {
			t.Run(tc.name+"/"+constructor.name, func(t *testing.T) {
				wasm := slices.Clone(tc.wasm)
				handler, err := constructor.new(wasm)
				if err != nil {
					t.Fatal(err)
				}
				defer handler.Close()
				clear(wasm)
				request := httptest.NewRequest(tc.method, "http://example.invalid/", nil).WithContext(ctx)
				for range 2 {
					response := httptest.NewRecorder()
					handler.ServeHTTP(response, request)
					if response.Code != tc.status || response.Body.String() != tc.body {
						t.Fatalf("response = %d %q, want %d %q", response.Code, response.Body, tc.status, tc.body)
					}
				}
				if err := handler.Close(); err != nil {
					t.Fatal(err)
				}
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				if response.Code != http.StatusServiceUnavailable {
					t.Fatalf("closed handler returned %d", response.Code)
				}
			})
		}
	}
}

func TestPreparedHTTPHandlerAppliesCoreMemoryLimit(t *testing.T) {
	for _, tc := range []struct {
		name, method string
		wasm         []byte
	}{
		{"preview2", http.MethodPost, preview2HTTP},
		{"preview3", http.MethodGet, preview3HTTP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			handler, err := wasi.PrepareHTTPHandlerWithLimits(ctx, tc.wasm, wasi.CommandConfig{}, wasi.CoreLimits{MemoryBytes: 1})
			if err != nil {
				t.Fatal(err)
			}
			defer handler.Close()

			request := httptest.NewRequest(tc.method, "http://example.invalid/", nil).WithContext(ctx)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusBadGateway {
				t.Fatalf("guest exceeded its memory limit and returned HTTP %d", response.Code)
			}
		})
	}
}

type trackedRequestBody struct {
	io.Reader
	closed bool
}

func (b *trackedRequestBody) Close() error {
	b.closed = true
	return nil
}

func TestPreview2HTTPClosesRequestIfResponseHandleCannotBeAllocated(t *testing.T) {
	ctx := context.Background()
	handler, err := wasi.PrepareHTTPHandler(ctx, preview2HTTP, wasi.CommandConfig{},
		component.WithResourcesHook(func(table *component.HandleTable) {
			if err := table.SetLimit(1); err != nil {
				t.Fatal(err)
			}
		}))
	if err != nil {
		t.Fatal(err)
	}
	defer handler.Close()

	body := &trackedRequestBody{Reader: http.NoBody}
	request := httptest.NewRequest("POST", "http://example.invalid/", body)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadGateway || !body.closed {
		t.Fatalf("response status = %d, request body closed = %t", response.Code, body.closed)
	}
}

func TestHTTPTransportUsesExplicitTCPCapability(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires the native test listener")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	local := netip.MustParseAddr("127.0.0.1")
	listener, err := socketnet.ListenTCP(netip.AddrPortFrom(local, 0))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_ = listener.SetDeadline(time.Now().Add(5 * time.Second))
	endpoint := listener.LocalAddrPort()
	address := fmt.Sprintf("http://manual.test:%d/hello", endpoint.Port())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		t.Fatal(err)
	}

	denied := wasi.NewHTTPTransport(nil, nil)
	defer denied.CloseIdleConnections()
	if _, err := denied.RoundTrip(req); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("denied request returned %v", err)
	}

	server := make(chan error, 1)
	go func() {
		conn, err := listener.AcceptTCP()
		if err != nil {
			server <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		reader := bufio.NewReader(conn)
		for range 2 {
			request, err := http.ReadRequest(reader)
			if err != nil {
				server <- err
				return
			}
			_ = request.Body.Close()
			if request.URL.Path != "/hello" || request.Host != fmt.Sprintf("manual.test:%d", endpoint.Port()) {
				server <- fmt.Errorf("unexpected Host or path: %s %v", request.Host, request.URL)
				return
			}
			if _, err := io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 4\r\n\r\npong"); err != nil {
				server <- err
				return
			}
		}
		server <- nil
	}()

	transport := wasi.NewHTTPTransport(func(_ context.Context, op p2.SocketOperation, addr netip.AddrPort) bool {
		return op == p2.TCPConnect && addr == endpoint
	}, func(_ context.Context, host string) ([]netip.Addr, error) {
		if host != "manual.test" {
			return nil, fmt.Errorf("unexpected lookup for %s", host)
		}
		return []netip.Addr{netip.MustParseAddr("192.0.2.1"), local}, nil
	})
	defer transport.CloseIdleConnections()
	for range 2 {
		response, err := transport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if err != nil || response.StatusCode != 200 || string(data) != "pong" {
			t.Fatalf("received %d %q, %v", response.StatusCode, data, err)
		}
	}
	if err := <-server; err != nil {
		t.Fatal(err)
	}
}

func TestHTTPTransportReturnsEarlyResponseDuringUpload(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires the native test listener")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	listener, err := socketnet.ListenTCP(netip.MustParseAddrPort("127.0.0.1:0"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_ = listener.SetDeadline(time.Now().Add(5 * time.Second))
	endpoint := listener.LocalAddrPort()
	server := make(chan error, 1)
	go func() {
		conn, err := listener.AcceptTCP()
		if err != nil {
			server <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := http.ReadRequest(bufio.NewReader(conn)); err != nil {
			server <- err
			return
		}
		_, err = io.WriteString(conn, "HTTP/1.1 413 Payload Too Large\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		server <- err
	}()

	input, upload := io.Pipe()
	defer upload.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+endpoint.String()+"/upload", input)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = 100
	transport := wasi.NewHTTPTransport(func(_ context.Context, op wasi.SocketOperation, addr netip.AddrPort) bool {
		return op == wasi.TCPConnect && addr == endpoint
	}, nil)
	defer transport.CloseIdleConnections()
	response, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("response status = %d, want 413", response.StatusCode)
	}
	if err := <-server; err != nil {
		t.Fatal(err)
	}
}
