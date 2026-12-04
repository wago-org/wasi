//go:build linux || (darwin && !tinygo)

package socketnet

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

func disconnectDatagram(fd int) error {
	addr := unix.RawSockaddr{Family: unix.AF_UNSPEC}
	_, _, err := unix.Syscall(unix.SYS_CONNECT, uintptr(fd), uintptr(unsafe.Pointer(&addr)), unsafe.Sizeof(addr))
	if err != 0 {
		return err
	}
	return nil
}
