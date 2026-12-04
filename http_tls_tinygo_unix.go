//go:build tinygo && (darwin || (linux && wasi_libcurl))

package wasi

import (
	"context"
	"net"
	"net/netip"
	"os"

	"github.com/wago-org/wasi/internal/httptls"
)

func (t *HTTPTransport) dialHTTPS(ctx context.Context, host string, destination netip.AddrPort) (net.Conn, error) {
	return httptls.Dial(ctx, host, destination, t.rootCA)
}

func setHTTPTransportRootCA(t *HTTPTransport, path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	t.rootCA = path
	return nil
}
