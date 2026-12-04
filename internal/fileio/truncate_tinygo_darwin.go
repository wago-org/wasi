//go:build darwin && tinygo

package fileio

import (
	"os"
	"runtime"

	"github.com/wago-org/wasi/internal/tinygodarwin"
)

// Truncate resizes the open descriptor rather than reopening File.Name.
func Truncate(file *os.File, size int64) error {
	err := tinygodarwin.Ftruncate(int(file.Fd()), size)
	runtime.KeepAlive(file)
	return err
}
