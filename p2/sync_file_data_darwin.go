//go:build darwin && !tinygo

package p2

import (
	"os"

	"golang.org/x/sys/unix"
)

func syncFileData(file *os.File) error { return unix.Fsync(int(file.Fd())) }
