//go:build darwin || linux

package socketnet

import (
	"net/netip"
	"runtime"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"
)

func TestIPv6SocketAddressZones(t *testing.T) {
	name := "lo"
	if runtime.GOOS == "darwin" {
		name = "lo0"
	}
	ip := netip.IPv6Loopback()
	named, err := toSockaddr(netip.AddrPortFrom(ip.WithZone(name), 80))
	if err != nil {
		t.Fatal(err)
	}
	index := named.(*unix.SockaddrInet6).ZoneId
	if index == 0 {
		t.Fatal("loopback resolved to interface index zero")
	}
	numeric := netip.AddrPortFrom(ip.WithZone(strconv.FormatUint(uint64(index), 10)), 80)
	if got := fromSockaddr(named); got != numeric {
		t.Fatalf("round trip = %s, want %s", got, numeric)
	}
	if addr, err := toSockaddr(numeric); err != nil || addr.(*unix.SockaddrInet6).ZoneId != index {
		t.Fatalf("numeric zone converted to %v, %v", addr, err)
	}
	if _, err := toSockaddr(netip.AddrPortFrom(ip.WithZone(name+"\x00suffix"), 80)); err == nil {
		t.Fatal("interface lookup accepted an embedded NUL")
	}
}
