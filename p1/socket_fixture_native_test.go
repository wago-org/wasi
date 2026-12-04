//go:build linux || (darwin && !tinygo)

package p1_test

import (
	"net/netip"
	"os"

	"golang.org/x/sys/unix"
)

func openLoopbackListenerFile() (*os.File, netip.AddrPort, error) {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, netip.AddrPort{}, err
	}
	unix.CloseOnExec(fd)
	success := false
	defer func() {
		if !success {
			_ = unix.Close(fd)
		}
	}()
	ip := [4]byte{127, 0, 0, 1}
	if err := unix.Bind(fd, &unix.SockaddrInet4{Addr: ip}); err != nil {
		return nil, netip.AddrPort{}, err
	}
	if err := unix.Listen(fd, 1); err != nil {
		return nil, netip.AddrPort{}, err
	}
	bound, err := unix.Getsockname(fd)
	if err != nil {
		return nil, netip.AddrPort{}, err
	}
	success = true
	addr := netip.AddrPortFrom(netip.AddrFrom4(ip), uint16(bound.(*unix.SockaddrInet4).Port))
	return os.NewFile(uintptr(fd), "loopback listener"), addr, nil
}
