//go:build !tinygo

package wasi

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"time"
)

type HTTPTransport = http.Transport

func newHTTPTransport(policy SocketPolicy, lookup func(context.Context, string) ([]netip.Addr, error)) *HTTPTransport {
	return &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return dialHTTP(ctx, network, address, policy, lookup, dialPlainHTTP)
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
}

func setHTTPTransportRootCA(t *HTTPTransport, path string) error {
	pem, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return errors.New("no PEM certificates found")
	}
	t.TLSClientConfig = &tls.Config{RootCAs: roots}
	return nil
}
