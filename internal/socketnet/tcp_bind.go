//go:build darwin || linux || windows

package socketnet

import (
	"context"
	"net"
	"net/netip"
	"syscall"
	"time"
)

// TCPBinding holds a local port before connect or listen transfers ownership.
type TCPBinding struct {
	fd   int
	addr netip.AddrPort
}

func BindTCP(addr netip.AddrPort) (*TCPBinding, error) {
	binding, err := OpenTCP(addr.Addr().Is6())
	if err != nil {
		return nil, err
	}
	if err := binding.Bind(addr); err != nil {
		_ = binding.Close()
		return nil, err
	}
	return binding, nil
}

// OpenTCP creates an unbound socket for setting options before use.
func OpenTCP(ipv6 bool) (*TCPBinding, error) {
	family := socketFamily4
	if ipv6 {
		family = socketFamily6
	}
	fd, err := socketOpen(family, socketStream, socketProtocolTCP)
	if err != nil {
		return nil, err
	}
	binding := &TCPBinding{fd: fd}
	success := false
	defer func() {
		if !success {
			_ = binding.Close()
		}
	}()
	if err := socketCloseOnExec(fd); err != nil {
		return nil, err
	}
	if err := socketSetNonblock(fd, true); err != nil {
		return nil, err
	}
	if err := configureTCPBindSocket(fd); err != nil {
		return nil, err
	}
	if ipv6 {
		if err := socketSetOption(fd, socketProtocol6, socketIPv6Only, 1); err != nil {
			return nil, err
		}
	}
	success = true
	return binding, nil
}

func (s *TCPBinding) Bind(addr netip.AddrPort) error {
	if s.fd == -1 {
		return net.ErrClosed
	}
	sa, err := toSockaddr(addr)
	if err != nil {
		return err
	}
	if err := socketBind(s.fd, sa); err != nil {
		return err
	}
	local, err := socketName(s.fd)
	if err != nil {
		return err
	}
	s.addr = fromSockaddr(local)
	return nil
}

func (s *TCPBinding) LocalAddrPort() netip.AddrPort { return s.addr }

func (s *TCPBinding) take() int {
	fd := s.fd
	s.fd = -1
	s.addr = netip.AddrPort{}
	return fd
}

func (s *TCPBinding) Close() error {
	fd := s.take()
	if fd == -1 {
		return net.ErrClosed
	}
	return closeSocket(fd)
}

// Listen consumes the binding on success. If the platform has already entered
// the listening state and cannot adopt the descriptor, it closes the socket.
func (s *TCPBinding) Listen(backlog uint64) (*TCPListener, error) {
	if s.fd == -1 {
		return nil, net.ErrClosed
	}
	if backlog == 0 {
		backlog = socketMaxBacklog
	}
	if err := socketListen(s.fd, int(min(backlog, 1<<31-1))); err != nil {
		return nil, err
	}
	addr := s.addr
	return adoptTCPListener(s.take(), addr)
}

// Connect consumes the binding even if the connection fails.
func (s *TCPBinding) Connect(ctx context.Context, remote netip.AddrPort) (*TCPConn, error) {
	fd := s.take()
	if fd == -1 {
		return nil, net.ErrClosed
	}
	if err := connectSocket(ctx, fd, remote); err != nil {
		_ = closeSocket(fd)
		return nil, err
	}
	return adoptTCPConn(fd, remote)
}

func connectSocket(ctx context.Context, fd int, remote netip.AddrPort) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	sa, err := toSockaddr(remote)
	if err != nil {
		return err
	}
	err = socketConnect(fd, sa)
	if err != syscall.EINPROGRESS && err != syscall.EINTR {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		wait := 10 * time.Millisecond
		if deadline, ok := ctx.Deadline(); ok {
			wait = min(wait, time.Until(deadline))
			if wait <= 0 {
				return context.DeadlineExceeded
			}
		}
		revents, err := socketPoll(fd, socketPollWrite, int((wait+time.Millisecond-1)/time.Millisecond))
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		if revents == 0 {
			continue
		}
		errno, err := socketGetOption(fd, socketLevel, socketError)
		if err != nil {
			return err
		}
		if errno != 0 {
			return socketConnectError(errno)
		}
		return nil
	}
}
