//go:build !tinygo && (darwin || linux)

package socketnet

import (
	"net"
	"net/netip"
	"os"
)

func adoptTCPListener(fd int, _ netip.AddrPort) (*TCPListener, error) {
	file := os.NewFile(uintptr(fd), "wasi tcp listener")
	defer file.Close()
	listener, err := net.FileListener(file)
	if err != nil {
		return nil, err
	}
	return &TCPListener{TCPListener: listener.(*net.TCPListener), preserveOptions: true}, nil
}

func adoptTCPConn(fd int, _ netip.AddrPort) (*TCPConn, error) {
	file := os.NewFile(uintptr(fd), "wasi tcp connection")
	defer file.Close()
	var keepAlive [4]uint64
	var available [4]bool
	source := &TCPBinding{fd: fd}
	for option := KeepAlive; option <= KeepAliveCount; option++ {
		value, err := source.GetTCPOption(option, false)
		keepAlive[option], available[option] = value, err == nil
	}
	conn, err := net.FileConn(file)
	if err != nil {
		return nil, err
	}
	wrapped := &TCPConn{conn.(*net.TCPConn)}
	for option := KeepAlive; option <= KeepAliveCount; option++ {
		if available[option] {
			_ = wrapped.SetTCPOption(option, false, keepAlive[option])
		}
	}
	return wrapped, nil
}
