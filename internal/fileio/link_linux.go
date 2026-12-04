//go:build linux

package fileio

import (
	"errors"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// LinkFileAt creates a hard link to a pinned source in a pinned directory.
// leaf must be a single name within parent.
func LinkFileAt(source, parent *os.File, leaf string) error {
	sourceFD, parentFD := int(source.Fd()), int(parent.Fd())
	err := unix.Linkat(sourceFD, "", parentFD, leaf, unix.AT_EMPTY_PATH)
	if !errors.Is(err, unix.ENOENT) {
		return err
	}
	// Unprivileged callers can name the same descriptor through procfs.
	procFD, err := unix.Open("/proc/self/fd", unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_PATH, 0)
	if err != nil {
		return unix.ENOTSUP
	}
	defer unix.Close(procFD)
	var fs unix.Statfs_t
	if err := unix.Fstatfs(procFD, &fs); err != nil || fs.Type != unix.PROC_SUPER_MAGIC {
		return unix.ENOTSUP
	}
	return unix.Linkat(procFD, strconv.Itoa(sourceFD), parentFD, leaf, unix.AT_SYMLINK_FOLLOW)
}
