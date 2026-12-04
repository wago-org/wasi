//go:build tinygo && (darwin || linux)

package core

import (
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

// TinyGo's os.File has no RawConn. The instance state lock keeps owned
// descriptors open for the duration of each host operation.
func controlHostFD(file *os.File, operation func(uintptr)) error {
	fd := file.Fd()
	if fd == ^uintptr(0) {
		return unix.EBADF
	}
	operation(fd)
	runtime.KeepAlive(file)
	return nil
}
