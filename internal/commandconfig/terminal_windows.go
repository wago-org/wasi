package commandconfig

import (
	"os"

	"golang.org/x/sys/windows"
)

func isTerminal(file *os.File) bool {
	return terminalFD(file, func(fd uintptr) bool {
		var mode uint32
		return windows.GetConsoleMode(windows.Handle(fd), &mode) == nil
	})
}
