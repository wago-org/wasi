//go:build windows || (tinygo && (darwin || linux))

package socketnet

import (
	"context"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
	"syscall"
	"time"
)

// socket owns a nonblocking descriptor and keeps it live until pending
// readiness waits finish.
type socket struct {
	// Keep a descriptor valid for the duration of each syscall. TinyGo's
	// RWMutex can deadlock when another reader arrives while close is waiting.
	mu                          sync.Mutex
	polls                       sync.WaitGroup
	fd                          int
	closed                      bool
	local, remote               netip.AddrPort
	readDeadline, writeDeadline time.Time
}

func openSocket(addr netip.AddrPort, kind int) (*socket, error) {
	family := socketFamily6
	if addr.Addr().Is4() {
		family = socketFamily4
	}
	fd, err := socketOpen(family, kind, 0)
	if err != nil {
		return nil, err
	}
	s, err := adoptSocket(fd)
	if err != nil {
		return nil, err
	}
	if family == socketFamily6 {
		if err := socketSetOption(fd, socketProtocol6, socketIPv6Only, 1); err != nil {
			s.Close()
			return nil, err
		}
	}
	return s, nil
}

func adoptSocket(fd int) (*socket, error) {
	if err := socketCloseOnExec(fd); err != nil {
		closeSocket(fd)
		return nil, err
	}
	if err := socketSetNonblock(fd, true); err != nil {
		closeSocket(fd)
		return nil, err
	}
	if err := suppressSIGPIPE(fd); err != nil {
		closeSocket(fd)
		return nil, err
	}
	return &socket{fd: fd}, nil
}

func (s *socket) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return net.ErrClosed
	}
	s.closed = true
	s.mu.Unlock()

	// No new polls can register after closed is set. Wait for existing
	// polls before the descriptor is closed and may be reused.
	s.polls.Wait()
	return closeSocket(s.fd)
}

func (s *socket) withFD(op func(int) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return net.ErrClosed
	}
	return op(s.fd)
}

func (s *socket) controlFD(op func(int) error) error { return s.withFD(op) }

func (s *socket) io(ctx context.Context, write bool, op func(int) error) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := s.withFD(func(fd int) error {
			deadline := s.readDeadline
			if write {
				deadline = s.writeDeadline
			}
			if !deadline.IsZero() && !time.Now().Before(deadline) {
				return os.ErrDeadlineExceeded
			}
			return op(fd)
		})
		if err == syscall.EINTR {
			continue
		}
		if err != syscall.EAGAIN {
			return err
		}
		if err := s.wait(write); err != nil {
			return err
		}
	}
}

func (s *socket) wait(write bool) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return net.ErrClosed
	}
	events, deadline := int16(socketPollRead), s.readDeadline
	if write {
		events, deadline = socketPollWrite, s.writeDeadline
	}
	s.polls.Add(1)
	s.mu.Unlock()
	defer s.polls.Done()

	// A readiness poll can block while the opposite direction is ready
	// for I/O. Keep the descriptor alive without holding the socket lock.
	const interval = 10 * time.Millisecond
	wait := interval
	if !deadline.IsZero() {
		wait = min(wait, time.Until(deadline))
		if wait <= 0 {
			return os.ErrDeadlineExceeded
		}
	}
	err := pollRawSocket(s.fd, events, wait)
	if err == syscall.EINTR {
		return nil
	}
	return err
}

func pollRawSocket(fd int, events int16, wait time.Duration) error {
	_, err := socketPoll(fd, events, int((wait+time.Millisecond-1)/time.Millisecond))
	return err
}

func (s *socket) SetDeadline(deadline time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return net.ErrClosed
	}
	s.readDeadline, s.writeDeadline = deadline, deadline
	return nil
}

func (s *socket) SetReadDeadline(deadline time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return net.ErrClosed
	}
	s.readDeadline = deadline
	return nil
}

func (s *socket) SetWriteDeadline(deadline time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return net.ErrClosed
	}
	s.writeDeadline = deadline
	return nil
}

func (s *socket) LocalAddrPort() netip.AddrPort  { return s.local }
func (s *socket) RemoteAddrPort() netip.AddrPort { return s.remote }

func (s *socket) loadLocal() error {
	addr, err := socketName(s.fd)
	if err != nil {
		return err
	}
	s.local = fromSockaddr(addr)
	return nil
}

func (s *socket) bind(addr netip.AddrPort) error {
	sa, err := toSockaddr(addr)
	if err != nil {
		return err
	}
	if err := socketBind(s.fd, sa); err != nil {
		return err
	}
	return s.loadLocal()
}

func (s *socket) SetReadBuffer(size int) error {
	return s.setOption(socketLevel, socketReceiveBuffer, size)
}

func (s *socket) SetWriteBuffer(size int) error {
	return s.setOption(socketLevel, socketSendBuffer, size)
}

func (s *socket) setOption(level, option, value int) error {
	return s.withFD(func(fd int) error {
		return socketSetOption(fd, level, option, value)
	})
}

type TCPConn struct{ *socket }

func (c *TCPConn) LocalAddr() net.Addr  { return net.TCPAddrFromAddrPort(c.local) }
func (c *TCPConn) RemoteAddr() net.Addr { return net.TCPAddrFromAddrPort(c.remote) }

func DialTCP(ctx context.Context, local, remote netip.AddrPort) (*TCPConn, error) {
	s, err := openSocket(remote, socketStream)
	if err != nil {
		return nil, err
	}
	connected := false
	defer func() {
		if !connected {
			s.Close()
		}
	}()
	if local.IsValid() {
		if err := s.bind(local); err != nil {
			return nil, err
		}
	}
	if err := connectSocket(ctx, s.fd, remote); err != nil {
		return nil, err
	}
	if err := s.setTCPEndpoints(remote); err != nil {
		return nil, err
	}
	connected = true
	return &TCPConn{s}, nil
}

func adoptTCPConn(fd int, remote netip.AddrPort) (*TCPConn, error) {
	s, err := adoptSocket(fd)
	if err != nil {
		return nil, err
	}
	if err := s.setTCPEndpoints(remote); err != nil {
		s.Close()
		return nil, err
	}
	return &TCPConn{s}, nil
}

func (s *socket) setTCPEndpoints(remote netip.AddrPort) error {
	s.remote = remote
	if err := s.loadLocal(); err != nil {
		return err
	}
	return configureConnectedSocket(s.fd)
}

func adoptTCPListener(fd int, addr netip.AddrPort) (*TCPListener, error) {
	s, err := adoptSocket(fd)
	if err != nil {
		return nil, err
	}
	s.local = addr
	return &TCPListener{socket: s, preserveOptions: true}, nil
}

func (c *TCPConn) Read(buf []byte) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	var n int
	err := c.io(context.Background(), false, func(fd int) error {
		var err error
		n, err = socketRead(fd, buf)
		return err
	})
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, io.EOF
	}
	return n, nil
}

func (c *TCPConn) Write(buf []byte) (int, error) {
	written := 0
	for written < len(buf) {
		var n int
		err := c.io(context.Background(), true, func(fd int) error {
			var err error
			n, err = socketSend(fd, buf[written:], sendFlags)
			return err
		})
		if err != nil {
			return written, err
		}
		if n == 0 {
			return written, io.ErrShortWrite
		}
		written += n
	}
	return written, nil
}

func (c *TCPConn) CloseRead() error {
	return c.withFD(func(fd int) error { return socketShutdown(fd, socketShutRead) })
}

func (c *TCPConn) CloseWrite() error {
	return c.withFD(func(fd int) error { return socketShutdown(fd, socketShutWrite) })
}

type TCPListener struct {
	*socket
	preserveOptions bool
}

func ListenTCP(addr netip.AddrPort) (*TCPListener, error) {
	s, err := openSocket(addr, socketStream)
	if err != nil {
		return nil, err
	}
	if err := s.bind(addr); err != nil {
		s.Close()
		return nil, err
	}
	if err := socketListen(s.fd, socketMaxBacklog); err != nil {
		s.Close()
		return nil, err
	}
	return &TCPListener{socket: s}, nil
}

func (l *TCPListener) AcceptTCP() (*TCPConn, error) {
	var fd int
	var remote socketAddress
	err := l.io(context.Background(), false, func(listenFD int) error {
		var err error
		fd, remote, err = socketAccept(listenFD)
		return err
	})
	if err != nil {
		return nil, err
	}
	conn, err := adoptTCPConn(fd, fromSockaddr(remote))
	if err != nil {
		return nil, err
	}
	if l.preserveOptions {
		inheritTCPOptions(l, conn)
	}
	return conn, nil
}
