//go:build darwin || linux

package socketnet

import (
	"context"
	"net/netip"
	"time"

	"golang.org/x/sys/unix"
)

// SetUDPPeer associates a datagram socket and returns its selected local
// endpoint. An invalid peer disconnects it without closing the descriptor.
func (c *UDPConn) SetUDPPeer(peer netip.AddrPort) (netip.AddrPort, error) {
	var local netip.AddrPort
	err := c.controlFD(func(fd int) error {
		if peer.IsValid() {
			addr, err := toSockaddr(peer)
			if err != nil {
				return err
			}
			if err := socketConnect(fd, addr); err != nil {
				return err
			}
		} else if err := disconnectDatagram(fd); err != nil {
			// Darwin may report EAFNOSUPPORT or EINVAL after clearing the peer.
			if _, peerErr := socketPeerName(fd); peerErr != unix.ENOTCONN {
				return err
			}
		}
		addr, err := socketName(fd)
		if err == nil {
			local = fromSockaddr(addr)
		}
		return err
	})
	return local, err
}

func (c *UDPConn) TryReceive(buf []byte) (n int, from netip.AddrPort, err error) {
	err = c.controlFD(func(fd int) error {
		var source unix.Sockaddr
		n, source, err = socketRecvFrom(fd, buf, unix.MSG_DONTWAIT|unix.MSG_TRUNC)
		if err != nil {
			return err
		}
		if n > len(buf) {
			return unix.EMSGSIZE
		}
		from = fromSockaddr(source)
		return nil
	})
	return n, from, err
}

func (c *UDPConn) TrySend(buf []byte, addr netip.AddrPort) error {
	var to unix.Sockaddr
	if addr.IsValid() {
		var err error
		to, err = toSockaddr(addr)
		if err != nil {
			return err
		}
	}
	return c.controlFD(func(fd int) error {
		return socketSendTo(fd, buf, unix.MSG_DONTWAIT, to)
	})
}

func (c *UDPConn) DatagramReady(write bool) bool {
	ready, err := c.pollDatagram(write, 0)
	return ready || err != nil
}

func (c *UDPConn) WaitDatagram(ctx context.Context, write bool) error {
	for ctx.Err() == nil {
		timeout := 10 * time.Millisecond
		if deadline, ok := ctx.Deadline(); ok {
			timeout = min(timeout, time.Until(deadline))
			if timeout <= 0 {
				return context.DeadlineExceeded
			}
		}
		ready, err := c.pollDatagram(write, int((timeout+time.Millisecond-1)/time.Millisecond))
		if err == unix.EINTR {
			continue
		}
		if ready || err != nil {
			return nil // ready connections and I/O errors both wake pollables
		}
	}
	return ctx.Err()
}

func (c *UDPConn) pollDatagram(write bool, timeout int) (ready bool, err error) {
	events := int16(unix.POLLIN)
	if write {
		events = unix.POLLOUT
	}
	err = c.controlFD(func(fd int) error {
		revents, pollErr := socketPoll(fd, events, timeout)
		ready = revents != 0
		return pollErr
	})
	return ready, err
}

func (c *UDPConn) BufferSize(write bool) (int, error) {
	opt := unix.SO_RCVBUF
	if write {
		opt = unix.SO_SNDBUF
	}
	var size int
	err := c.controlFD(func(fd int) error {
		var err error
		size, err = socketGetOption(fd, unix.SOL_SOCKET, opt)
		return err
	})
	return size, err
}
