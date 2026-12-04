//go:build darwin && tinygo

package p2

import (
	"os"
	"syscall"
)

func syncFileData(file *os.File) error { return syscall.Fsync(int(file.Fd())) }
