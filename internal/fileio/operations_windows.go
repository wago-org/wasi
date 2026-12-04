package fileio

import (
	"os"
	"runtime"

	"golang.org/x/sys/windows"
)

func Truncate(file *os.File, size int64) error {
	err := windows.Ftruncate(windows.Handle(file.Fd()), size)
	runtime.KeepAlive(file)
	return err
}

func Sync(file *os.File) error {
	err := windows.FlushFileBuffers(windows.Handle(file.Fd()))
	runtime.KeepAlive(file)
	if err == windows.ERROR_INVALID_HANDLE {
		return os.ErrClosed
	}
	return err
}
