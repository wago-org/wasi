//go:build darwin || linux

package socketnet

import (
	"net/netip"
	"strconv"

	"golang.org/x/sys/unix"
)

func toSockaddr(addr netip.AddrPort) (unix.Sockaddr, error) {
	ip := addr.Addr()
	if ip.Is4() {
		return &unix.SockaddrInet4{Port: int(addr.Port()), Addr: ip.As4()}, nil
	}
	if !ip.Is6() {
		return nil, unix.EAFNOSUPPORT
	}
	zone, err := IPv6ScopeID(ip.Zone())
	if err != nil {
		return nil, err
	}
	return &unix.SockaddrInet6{Port: int(addr.Port()), Addr: ip.As16(), ZoneId: zone}, nil
}

func fromSockaddr(addr unix.Sockaddr) netip.AddrPort {
	switch addr := addr.(type) {
	case *unix.SockaddrInet4:
		return netip.AddrPortFrom(netip.AddrFrom4(addr.Addr), uint16(addr.Port))
	case *unix.SockaddrInet6:
		ip := netip.AddrFrom16(addr.Addr)
		if addr.ZoneId != 0 {
			ip = ip.WithZone(strconv.FormatUint(uint64(addr.ZoneId), 10))
		}
		return netip.AddrPortFrom(ip, uint16(addr.Port))
	default:
		return netip.AddrPort{}
	}
}
