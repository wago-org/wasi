//go:build !tinygo

package commandconfig

import (
	"os"

	"golang.org/x/sys/unix"
)

func isTerminal(file *os.File) bool {
	return terminalFD(file, func(fd uintptr) bool {
		_, err := unix.IoctlGetTermios(int(fd), unix.TIOCGETA)
		return err == nil
	})
}
