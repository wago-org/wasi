//go:build darwin && !tinygo

package filetimes

import (
	"os"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func SetFile(f *os.File, atime, mtime time.Time) error {
	at, err := unix.TimeToTimespec(atime)
	if err != nil {
		return unix.EOVERFLOW
	}
	mt, err := unix.TimeToTimespec(mtime)
	if err != nil {
		return unix.EOVERFLOW
	}
	// Darwin's futimens uses fsetattrlist. Attribute order follows the bitmap:
	// modification time precedes access time, each a native 64-bit timespec.
	attrs := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT,
		Commonattr: unix.ATTR_CMN_MODTIME | unix.ATTR_CMN_ACCTIME}
	times := [2]unix.Timespec{mt, at}
	_, _, errno := syscall.Syscall6(unix.SYS_FSETATTRLIST, f.Fd(),
		uintptr(unsafe.Pointer(&attrs)), uintptr(unsafe.Pointer(&times[0])),
		unsafe.Sizeof(times), 0, 0)
	runtime.KeepAlive(f)
	if errno != 0 {
		return errno
	}
	return nil
}
