//go:build tinygo && !darwin && (!linux || !wasi_libcurl)

package wasi

import (
	"context"
	"errors"
	"net"
	"net/netip"
)

func (*HTTPTransport) dialHTTPS(context.Context, string, netip.AddrPort) (net.Conn, error) {
	return nil, errors.New("wasi: HTTPS requires a supplied RoundTripper in this TinyGo build")
}

func setHTTPTransportRootCA(*HTTPTransport, string) error {
	return errors.New("custom HTTPS roots require a supplied RoundTripper in this TinyGo build")
}
