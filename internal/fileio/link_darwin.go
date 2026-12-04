package fileio

import (
	"os"

	"golang.org/x/sys/unix"
)

// Darwin's SDK defines these in fcntl.h and errno.h respectively.
const (
	darwinATResolveBeneath = 0x2000
	DarwinErrNotCapable    = unix.Errno(107)
)

// LinkAtBeneath follows the source symlink and confines both lookups to
// their starting descriptors in the same syscall that creates the link.
func LinkAtBeneath(linkat func(int, string, int, string, int) error, oldDir *os.File, oldName string, newDir *os.File, newName string) error {
	return linkat(int(oldDir.Fd()), oldName, int(newDir.Fd()), newName, unix.AT_SYMLINK_FOLLOW|darwinATResolveBeneath)
}
