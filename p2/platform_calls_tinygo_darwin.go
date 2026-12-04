//go:build darwin && tinygo

package p2

import (
	"github.com/wago-org/wasi/internal/tinygodarwin"
	sysunix "golang.org/x/sys/unix"
)

func platformDup(fd int) (int, error) { return tinygodarwin.Dup(fd) }

func platformOpenat(dirfd int, path string, flags int, mode uint32) (int, error) {
	return tinygodarwin.Openat(dirfd, path, flags, mode)
}

func platformMkdirat(dirfd int, path string, mode uint32) error {
	return tinygodarwin.Mkdirat(dirfd, path, mode)
}

func platformUnlinkat(dirfd int, path string, flags int) error {
	return tinygodarwin.Unlinkat(dirfd, path, flags)
}

func platformRenameat(oldDirfd int, oldPath string, newDirfd int, newPath string) error {
	return tinygodarwin.Renameat(oldDirfd, oldPath, newDirfd, newPath)
}

func platformLinkat(oldDirfd int, oldPath string, newDirfd int, newPath string, flags int) error {
	return tinygodarwin.Linkat(oldDirfd, oldPath, newDirfd, newPath, flags)
}

func platformReadlinkat(dirfd int, path string, buf []byte) (int, error) {
	return tinygodarwin.Readlinkat(dirfd, path, buf)
}

func platformSymlinkat(target string, newDirfd int, newPath string) error {
	return tinygodarwin.Symlinkat(target, newDirfd, newPath)
}

func platformUtimesNanoAt(dirfd int, path string, times []sysunix.Timespec, flags int) error {
	return tinygodarwin.UtimesNanoAt(dirfd, path, times, flags)
}
