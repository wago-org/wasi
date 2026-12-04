//go:build !tinygo || darwin || (linux && wasi_libcurl)

package wasi_test

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi"
	"github.com/wago-org/wasi/internal/socketnet"
	"github.com/wago-org/wasi/p2"
	"github.com/wago-org/wasi/p3"
)

//go:embed p2/testdata/http.wasm
var preview2HTTPClient []byte

//go:embed p3/testdata/http.wasm
var preview3HTTPClient []byte

type fixtureHTTPTransport struct {
	transport http.RoundTripper
	authority string
	reused    atomic.Bool
}

func (t *fixtureHTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.String() != "https://example.invalid/" {
		return nil, fmt.Errorf("unexpected guest target %s", req.URL)
	}
	// Send the guest's fixed target to the ephemeral, trusted test server.
	ctx := httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		if info.Reused {
			t.reused.Store(true)
		}
	}})
	target := *req.URL
	target.Host = t.authority
	req = req.WithContext(ctx)
	req.URL, req.Host = &target, ""
	return t.transport.RoundTrip(req)
}

func TestHTTPGuestTLSBothPreviews(t *testing.T) {
	endpoint := os.Getenv("WAGO_WASI_HTTPS_FIXTURE_ADDR")
	if endpoint == "" {
		t.Log("set WAGO_WASI_HTTPS_FIXTURE_ADDR and WAGO_WASI_HTTPS_FIXTURE_CA to run the TLS guest fixture")
		return
	}
	peer, err := netip.ParseAddrPort(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	ca := os.Getenv("WAGO_WASI_HTTPS_FIXTURE_CA")
	if ca == "" {
		t.Fatal("missing WAGO_WASI_HTTPS_FIXTURE_CA")
	}
	cfg := wasi.HTTPTransportConfig{
		RootCAFile: ca,
		SocketPolicy: func(_ context.Context, op wasi.SocketOperation, address netip.AddrPort) bool {
			return op == wasi.TCPConnect && address == peer
		},
		LookupIP: func(_ context.Context, host string) ([]netip.Addr, error) {
			if host != "example.com" {
				return nil, fmt.Errorf("unexpected lookup for %q", host)
			}
			return []netip.Addr{netip.MustParseAddr("192.0.2.1"), peer.Addr()}, nil
		},
	}
	transport, err := wasi.NewHTTPTransportWithConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer transport.CloseIdleConnections()
	_, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	client := &fixtureHTTPTransport{transport: transport, authority: net.JoinHostPort("example.com", port)}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	rt, err := component.NewRuntime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	invoke := func(in *component.Instance, want uint32, args ...component.Value) error {
		values, err := in.Invoke(ctx, "exercise", args...)
		if err == nil && (len(values) != 1 || values[0] != want) {
			return fmt.Errorf("guest returned %v, want [%d]", values, want)
		}
		return err
	}
	if err := p2.WithInstance(ctx, rt, preview2HTTPClient, p2.Config{HTTPTransport: client}, func(in *component.Instance) error {
		return invoke(in, http.StatusCreated)
	}); err != nil {
		t.Fatalf("Preview 2 HTTPS: %v", err)
	}
	var output bytes.Buffer
	preview3 := p3.Config{HTTPTransport: client, Stdin: strings.NewReader("ping"), Stdout: &output}
	if err := p3.WithInstance(ctx, rt, preview3HTTPClient, preview3, func(in *component.Instance) error {
		return invoke(in, http.StatusCreated, true)
	}); err != nil {
		t.Fatalf("Preview 3 HTTPS: %v", err)
	}
	if output.String() != "pong" {
		t.Fatalf("Preview 3 HTTPS output = %q, want pong", output.String())
	}
	if !client.reused.Load() {
		t.Fatal("Preview 3 did not reuse the connection released by Preview 2")
	}
	untrusted := wasi.NewHTTPTransport(cfg.SocketPolicy, cfg.LookupIP)
	defer untrusted.CloseIdleConnections()
	noCA := &fixtureHTTPTransport{transport: untrusted, authority: client.authority}
	if err := p2.WithInstance(ctx, rt, preview2HTTPClient, p2.Config{HTTPTransport: noCA}, func(in *component.Instance) error {
		return invoke(in, 13) // TLS-certificate-error
	}); err != nil {
		t.Fatalf("Preview 2 untrusted HTTPS: %v", err)
	}
	if err := p3.WithInstance(ctx, rt, preview3HTTPClient, p3.Config{HTTPTransport: noCA}, func(in *component.Instance) error {
		return invoke(in, 13, false)
	}); err != nil {
		t.Fatalf("Preview 3 untrusted HTTPS: %v", err)
	}
}

func TestHTTPTransportHTTPSUsesSocketPolicyAndContext(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return
	}
	listener, err := socketnet.ListenTCP(netip.MustParseAddrPort("127.0.0.1:0"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	endpoint := listener.LocalAddrPort()
	_ = listener.SetDeadline(time.Now().Add(3 * time.Second))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://manual.test:%d/", endpoint.Port()), nil)
	if err != nil {
		t.Fatal(err)
	}
	lookup := func(_ context.Context, name string) ([]netip.Addr, error) {
		if name != "manual.test" {
			return nil, fmt.Errorf("unexpected TLS server name %q", name)
		}
		return []netip.Addr{endpoint.Addr()}, nil
	}
	denied := wasi.NewHTTPTransport(nil, lookup)
	defer denied.CloseIdleConnections()
	if _, err := denied.RoundTrip(req); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("denied HTTPS returned %v", err)
	}

	received := make(chan error, 1)
	release := make(chan struct{})
	defer close(release)
	go func() {
		conn, err := listener.AcceptTCP()
		if err != nil {
			received <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		var header [3]byte
		_, err = io.ReadFull(conn, header[:])
		if err == nil && (header[0] != 0x16 || header[1] != 3) {
			err = fmt.Errorf("expected TLS handshake record, received %x", header)
		}
		received <- err
		cancel()
		<-release
	}()
	allowed := wasi.NewHTTPTransport(func(_ context.Context, operation wasi.SocketOperation, address netip.AddrPort) bool {
		return operation == wasi.TCPConnect && address == endpoint
	}, lookup)
	defer allowed.CloseIdleConnections()
	if _, err := allowed.RoundTrip(req); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled HTTPS returned %v", err)
	}
	if err := <-received; err != nil {
		t.Fatal(err)
	}
}
