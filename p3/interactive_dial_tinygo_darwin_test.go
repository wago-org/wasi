//go:build darwin && tinygo

package p3_test

import (
	"context"
	"fmt"
	"io"
	"net/netip"
	"time"

	"github.com/wago-org/wasi/internal/tinygodarwin"
	"golang.org/x/sys/unix"
)

type tinyGoInteractiveConn struct {
	fd  int
	ctx context.Context
}

func dialInteractive(ctx context.Context, address string) (io.ReadWriteCloser, error) {
	addr, err := netip.ParseAddrPort(address)
	if err != nil {
		return nil, err
	}
	if !addr.Addr().Is4() {
		return nil, fmt.Errorf("interactive socket requires an IPv4 address, got %s", addr)
	}
	fd, err := tinygodarwin.Socket(unix.AF_INET, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, err
	}
	conn := &tinyGoInteractiveConn{fd: fd, ctx: ctx}
	if err := conn.connect(addr); err != nil {
		_ = tinygodarwin.Close(fd)
		return nil, err
	}
	return conn, nil
}

func (c *tinyGoInteractiveConn) connect(addr netip.AddrPort) error {
	if err := tinygodarwin.SetNonblock(c.fd, true); err != nil {
		return err
	}
	if err := tinygodarwin.SetsockoptInt(c.fd, unix.SOL_SOCKET, unix.SO_NOSIGPIPE, 1); err != nil {
		return err
	}
	err := tinygodarwin.Connect(c.fd, &unix.SockaddrInet4{Port: int(addr.Port()), Addr: addr.Addr().As4()})
	if err != unix.EINPROGRESS && err != unix.EINTR {
		return err
	}
	if err := c.wait(unix.POLLOUT); err != nil {
		return err
	}
	code, err := tinygodarwin.GetsockoptInt(c.fd, unix.SOL_SOCKET, unix.SO_ERROR)
	if err != nil {
		return err
	}
	if code != 0 {
		return unix.Errno(code)
	}
	return nil
}

func (c *tinyGoInteractiveConn) wait(events int16) error {
	for {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		timeout := 50 * time.Millisecond
		if deadline, ok := c.ctx.Deadline(); ok {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return context.DeadlineExceeded
			}
			timeout = min(timeout, remaining)
		}
		ready, err := tinygodarwin.Poll(c.fd, events, int((timeout+time.Millisecond-1)/time.Millisecond))
		if err != nil && err != unix.EINTR {
			return err
		}
		if ready != 0 {
			return nil
		}
	}
}

func (c *tinyGoInteractiveConn) Read(buf []byte) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	for {
		if err := c.wait(unix.POLLIN); err != nil {
			return 0, err
		}
		n, err := tinygodarwin.ReadSocket(c.fd, buf)
		if err == unix.EAGAIN || err == unix.EINTR {
			continue
		}
		if n == 0 && err == nil {
			err = io.EOF
		}
		return n, err
	}
}

func (c *tinyGoInteractiveConn) Write(buf []byte) (int, error) {
	written := 0
	for len(buf) != 0 {
		if err := c.wait(unix.POLLOUT); err != nil {
			return written, err
		}
		n, err := tinygodarwin.SendSocket(c.fd, buf, 0)
		if err == unix.EAGAIN || err == unix.EINTR {
			continue
		}
		written += n
		if err != nil {
			return written, err
		}
		if n == 0 {
			return written, io.ErrShortWrite
		}
		buf = buf[n:]
	}
	return written, nil
}

func (c *tinyGoInteractiveConn) Close() error { return tinygodarwin.Close(c.fd) }
