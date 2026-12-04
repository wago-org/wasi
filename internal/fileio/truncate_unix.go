//go:build linux || (darwin && !tinygo)

package fileio

import (
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

// Truncate resizes the open file. TinyGo's File.Truncate on Unix looks up the
// file again by name, which can differ from the descriptor's current path.
func Truncate(file *os.File, size int64) error {
	err := unix.Ftruncate(int(file.Fd()), size)
	runtime.KeepAlive(file)
	return err
}
