//go:build windows || (tinygo && (darwin || linux))

package socketnet

import (
	"context"
	"net/netip"
)

type UDPConn struct{ *socket }

func (c *UDPConn) LocalAddrPort() netip.AddrPort {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.local
}

func ListenUDP(addr netip.AddrPort) (*UDPConn, error) {
	s, err := openSocket(addr, socketDatagram)
	if err != nil {
		return nil, err
	}
	if err := s.bind(addr); err != nil {
		s.Close()
		return nil, err
	}
	return &UDPConn{s}, nil
}

func (c *UDPConn) ReadFromUDPAddrPort(buf []byte) (int, netip.AddrPort, error) {
	var n int
	var from socketAddress
	err := c.io(context.Background(), false, func(fd int) error {
		var err error
		n, from, err = socketRecvFrom(fd, buf, 0)
		return err
	})
	if err != nil {
		return 0, netip.AddrPort{}, err
	}
	return n, fromSockaddr(from), nil
}

func (c *UDPConn) WriteToUDPAddrPort(buf []byte, addr netip.AddrPort) (int, error) {
	sa, err := toSockaddr(addr)
	if err != nil {
		return 0, err
	}
	err = c.io(context.Background(), true, func(fd int) error {
		return socketSendTo(fd, buf, sendFlags, sa)
	})
	if err != nil {
		return 0, err
	}
	return len(buf), nil
}

func (c *UDPConn) WriteUDP(buf []byte) (int, error) {
	if err := c.io(context.Background(), true, func(fd int) error {
		return socketSendTo(fd, buf, sendFlags, nil)
	}); err != nil {
		return 0, err
	}
	return len(buf), nil
}

func (c *UDPConn) HopLimit() (int, error) {
	level, option := c.hopOption()
	var value int
	err := c.withFD(func(fd int) error {
		var err error
		value, err = socketGetOption(fd, level, option)
		return err
	})
	return value, err
}

func (c *UDPConn) SetHopLimit(hop int) error {
	level, option := c.hopOption()
	return c.setOption(level, option, hop)
}

func (c *UDPConn) hopOption() (int, int) {
	if c.LocalAddrPort().Addr().Is4() {
		return socketProtocol4, socketTTL
	}
	return socketProtocol6, socketUnicastHops
}
