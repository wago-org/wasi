package wasi

import (
	"errors"
	"net"
	"net/netip"

	"github.com/wago-org/wasi/internal/socketnet"
)

// ListenTCP opens a host TCP listener using the same network backend as WASI.
// Pass the listener to http.Server.Serve to host a component on Go or TinyGo.
// An address with port zero lets the OS choose a port, available through Addr.
func ListenTCP(addr netip.AddrPort) (net.Listener, error) {
	if !addr.IsValid() {
		return nil, errors.New("wasi: invalid TCP listen address")
	}
	listener, err := socketnet.ListenTCP(addr)
	if err != nil {
		return nil, err
	}
	return &tcpListener{listener}, nil
}

type tcpListener struct{ listener *socketnet.TCPListener }

func (l *tcpListener) Accept() (net.Conn, error) {
	conn, err := l.listener.AcceptTCP()
	if err != nil {
		return nil, err
	}
	return conn, nil
}

func (l *tcpListener) Addr() net.Addr {
	return net.TCPAddrFromAddrPort(l.listener.LocalAddrPort())
}

func (l *tcpListener) Close() error { return l.listener.Close() }
