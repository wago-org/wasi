//go:build !windows && (!tinygo || (!darwin && !linux))

package socketnet

import (
	"net"
	"net/netip"

	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

type UDPConn struct{ *net.UDPConn }

func ListenUDP(addr netip.AddrPort) (*UDPConn, error) {
	conn, err := net.ListenUDP(networkFor("udp", addr), net.UDPAddrFromAddrPort(addr))
	if err != nil {
		return nil, err
	}
	return &UDPConn{conn}, nil
}

func (c *UDPConn) LocalAddrPort() netip.AddrPort {
	return c.LocalAddr().(*net.UDPAddr).AddrPort()
}

func (c *UDPConn) WriteUDP(buf []byte) (int, error) { return c.UDPConn.Write(buf) }

func (c *UDPConn) HopLimit() (int, error) {
	if c.LocalAddrPort().Addr().Is4() {
		return ipv4.NewPacketConn(c.UDPConn).TTL()
	}
	return ipv6.NewPacketConn(c.UDPConn).HopLimit()
}

func (c *UDPConn) SetHopLimit(hop int) error {
	if c.LocalAddrPort().Addr().Is4() {
		return ipv4.NewPacketConn(c.UDPConn).SetTTL(hop)
	}
	return ipv6.NewPacketConn(c.UDPConn).SetHopLimit(hop)
}

func networkFor(network string, addr netip.AddrPort) string {
	if addr.Addr().Is4() {
		return network + "4"
	}
	return network + "6"
}
