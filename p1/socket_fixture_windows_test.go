package p1_test

import (
	"errors"
	"net/netip"
	"sync/atomic"
	"testing"

	"github.com/wago-org/wasi/p1"
	"golang.org/x/sys/windows"
)

func openLoopbackListener(t *testing.T) loopbackListener {
	t.Helper()
	var data windows.WSAData
	if err := windows.WSAStartup(0x0202, &data); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = windows.WSACleanup() })
	handle, err := windows.Socket(windows.AF_INET, windows.SOCK_STREAM, windows.IPPROTO_TCP)
	if err != nil {
		t.Fatal(err)
	}
	var transferred atomic.Bool
	t.Cleanup(func() {
		if !transferred.Load() {
			_ = windows.Closesocket(handle)
		}
	})
	if err := windows.Bind(handle, &windows.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}
	if err := windows.Listen(handle, 1); err != nil {
		t.Fatal(err)
	}
	bound, err := windows.Getsockname(handle)
	if err != nil {
		t.Fatal(err)
	}
	ip := bound.(*windows.SockaddrInet4)
	return loopbackListener{
		addr: netip.AddrPortFrom(netip.AddrFrom4(ip.Addr), uint16(ip.Port)),
		config: p1.Config{SocketHandles: []p1.SocketHandleOpener{func() (uintptr, error) {
			transferred.Store(true)
			return uintptr(handle), nil
		}}},
		closed: func() bool {
			_, err := windows.Getsockname(handle)
			return errors.Is(err, windows.WSAENOTSOCK)
		},
	}
}
