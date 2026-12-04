package socketnet

import (
	"context"
	"net/netip"
)

// SocketOperation identifies the address capability requested by the guest.
type SocketOperation string

const (
	UDPBind    SocketOperation = "udp-bind"
	UDPConnect SocketOperation = "udp-connect"
	UDPSend    SocketOperation = "udp-send"
	UDPReceive SocketOperation = "udp-receive"
	TCPBind    SocketOperation = "tcp-bind"
	TCPListen  SocketOperation = "tcp-listen"
	TCPAccept  SocketOperation = "tcp-accept"
	TCPConnect SocketOperation = "tcp-connect"
)

// SocketPolicy grants individual socket operations. For UDPReceive, address is
// the source of the datagram. For TCPAccept, it is the inbound peer. For an
// implicit bind, the address is the guest's
// requested wildcard address with port zero. Calls may run concurrently.
type SocketPolicy func(ctx context.Context, operation SocketOperation, address netip.AddrPort) bool

func AcceptsAddress(ipv6 bool, addr netip.AddrPort) bool {
	return addr.IsValid() && (ipv6 && addr.Addr().Is6() && !addr.Addr().Is4In6() || !ipv6 && addr.Addr().Is4())
}

func ValidTCPAddress(ipv6 bool, addr netip.AddrPort, remote bool) bool {
	ip := addr.Addr()
	return AcceptsAddress(ipv6, addr) && !ip.IsMulticast() &&
		ip != netip.AddrFrom4([4]byte{255, 255, 255, 255}) &&
		(!remote || addr.Port() != 0 && !ip.IsUnspecified())
}
