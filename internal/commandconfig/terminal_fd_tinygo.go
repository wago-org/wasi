//go:build tinygo && (darwin || linux || windows)

package commandconfig

import (
	"os"
	"runtime"
)

func terminalFD(file *os.File, check func(uintptr) bool) bool {
	fd := file.Fd()
	found := fd != ^uintptr(0) && check(fd)
	runtime.KeepAlive(file)
	return found
}
