//go:build darwin && tinygo

package p1_test

import (
	"net/netip"
	"os"

	"github.com/wago-org/wasi/internal/tinygodarwin"
	"golang.org/x/sys/unix"
)

func openLoopbackListenerFile() (*os.File, netip.AddrPort, error) {
	fd, err := tinygodarwin.Socket(unix.AF_INET, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, netip.AddrPort{}, err
	}
	success := false
	defer func() {
		if !success {
			_ = tinygodarwin.Close(fd)
		}
	}()
	if err := tinygodarwin.CloseOnExec(fd); err != nil {
		return nil, netip.AddrPort{}, err
	}
	ip := [4]byte{127, 0, 0, 1}
	if err := tinygodarwin.Bind(fd, &unix.SockaddrInet4{Addr: ip}); err != nil {
		return nil, netip.AddrPort{}, err
	}
	if err := tinygodarwin.Listen(fd, 1); err != nil {
		return nil, netip.AddrPort{}, err
	}
	bound, err := tinygodarwin.Getsockname(fd)
	if err != nil {
		return nil, netip.AddrPort{}, err
	}
	success = true
	addr := netip.AddrPortFrom(netip.AddrFrom4(ip), uint16(bound.(*unix.SockaddrInet4).Port))
	return os.NewFile(uintptr(fd), "loopback listener"), addr, nil
}
