//go:build !windows && (!tinygo || (!darwin && !linux))

package socketnet

import (
	"context"
	"net"
	"net/netip"
)

type TCPConn struct{ *net.TCPConn }

func DialTCP(ctx context.Context, local, remote netip.AddrPort) (*TCPConn, error) {
	dialer := net.Dialer{}
	if local.IsValid() {
		dialer.LocalAddr = net.TCPAddrFromAddrPort(local)
	}
	conn, err := dialer.DialContext(ctx, networkFor("tcp", remote), remote.String())
	if err != nil {
		return nil, err
	}
	return &TCPConn{conn.(*net.TCPConn)}, nil
}

func (c *TCPConn) LocalAddrPort() netip.AddrPort {
	return c.LocalAddr().(*net.TCPAddr).AddrPort()
}

func (c *TCPConn) RemoteAddrPort() netip.AddrPort {
	return c.RemoteAddr().(*net.TCPAddr).AddrPort()
}

type TCPListener struct {
	*net.TCPListener
	preserveOptions bool
}

func ListenTCP(addr netip.AddrPort) (*TCPListener, error) {
	listener, err := net.ListenTCP(networkFor("tcp", addr), net.TCPAddrFromAddrPort(addr))
	if err != nil {
		return nil, err
	}
	return &TCPListener{TCPListener: listener}, nil
}

func (l *TCPListener) LocalAddrPort() netip.AddrPort {
	return l.Addr().(*net.TCPAddr).AddrPort()
}

func (l *TCPListener) AcceptTCP() (*TCPConn, error) {
	conn, err := l.TCPListener.AcceptTCP()
	if err != nil {
		return nil, err
	}
	wrapped := &TCPConn{conn}
	if l.preserveOptions {
		inheritTCPOptions(l, wrapped)
	}
	return wrapped, nil
}
