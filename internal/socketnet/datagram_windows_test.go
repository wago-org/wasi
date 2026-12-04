package socketnet

import (
	"net/netip"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsDatagramReconnect(t *testing.T) {
	for _, address := range []string{"127.0.0.1:0", "[::1]:0"} {
		t.Run(address, func(t *testing.T) {
			conn, err := ListenUDP(netip.MustParseAddrPort(address))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			local := conn.LocalAddrPort()
			for _, port := range []uint16{42001, 42002} {
				peer := netip.AddrPortFrom(local.Addr(), port)
				if _, err := conn.SetUDPPeer(peer); err != nil {
					t.Fatalf("connect to %s: %v", peer, err)
				}
				rebound, err := conn.SetUDPPeer(netip.AddrPort{})
				if err != nil {
					current, peerErr := windows.Getpeername(windows.Handle(conn.fd))
					bound, bindErr := socketName(conn.fd)
					t.Fatalf("disconnect from %s: %v (peer %v, %v; local %v, %v)", peer, err, current, peerErr, bound, bindErr)
				}
				if rebound != local {
					t.Fatalf("disconnect changed explicit binding from %s to %s", local, rebound)
				}
				if current, err := windows.Getpeername(windows.Handle(conn.fd)); err != windows.WSAENOTCONN {
					t.Fatalf("disconnect left peer %v, getpeername error %v", current, err)
				}
			}
		})
	}
}
