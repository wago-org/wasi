package p2

import (
	"os"

	"golang.org/x/sys/unix"
)

func adviseFile(file *os.File, offset, length int64, advice uint32) error {
	hints := [...]int{unix.FADV_NORMAL, unix.FADV_SEQUENTIAL, unix.FADV_RANDOM, unix.FADV_WILLNEED, unix.FADV_DONTNEED, unix.FADV_NOREUSE}
	return unix.Fadvise(int(file.Fd()), offset, length, hints[advice])
}
