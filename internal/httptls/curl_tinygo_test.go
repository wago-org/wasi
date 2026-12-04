//go:build tinygo && (darwin || (linux && wasi_libcurl))

package httptls

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/wago-org/wasi/internal/socketnet"
	"github.com/wago-org/wasi/internal/wasihttp"
)

func TestTLSHandshakeHonorsCancellation(t *testing.T) {
	listener, err := socketnet.ListenTCP(netip.MustParseAddrPort("127.0.0.1:0"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_ = listener.SetDeadline(time.Now().Add(2 * time.Second))
	cancelled := make(chan struct{})
	accepted := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go func() {
		conn, err := listener.AcceptTCP()
		accepted <- err
		if err == nil {
			cancel()
			<-cancelled
			_ = conn.Close()
		}
	}()
	defer close(cancelled)
	conn, err := Dial(ctx, "localhost", listener.LocalAddrPort(), "")
	if conn != nil {
		conn.Close()
		t.Fatal("TLS handshake succeeded against a silent TCP peer")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("TLS handshake error = %v, want context.Canceled", err)
	}
	if err := <-accepted; err != nil {
		t.Fatal(err)
	}
}

func TestTLSConnectionVerifiesPeerAndExchangesHTTP(t *testing.T) {
	peer, ok := os.LookupEnv("WAGO_WASI_TLS_TEST_ENDPOINT")
	if !ok {
		t.Log("set WAGO_WASI_TLS_TEST_ENDPOINT and WAGO_WASI_TLS_TEST_CA to run the cross-compiler TLS fixture")
		return
	}
	addr, err := netip.ParseAddrPort(peer)
	if err != nil {
		t.Fatal(err)
	}
	ca := os.Getenv("WAGO_WASI_TLS_TEST_CA")
	if ca == "" {
		t.Fatal("missing WAGO_WASI_TLS_TEST_CA")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com/", nil)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := Dial(ctx, req.URL.Hostname(), addr, ca)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if err := req.Write(conn); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil || response.StatusCode != 200 || string(data) != "tls=304 name=example.com" {
		t.Fatalf("response = %d %q, %v", response.StatusCode, data, err)
	}

	for _, bad := range []struct{ host, ca string }{{"example.com", ""}, {"mismatched.test", ca}} {
		unexpected, err := Dial(ctx, bad.host, addr, bad.ca)
		if unexpected != nil {
			_ = unexpected.Close()
		}
		if wasihttp.TransportError(err) != wasihttp.TLSCertificateError {
			t.Fatalf("Dial(%s) = %v, want certificate rejection", bad.host, err)
		}
	}
}
