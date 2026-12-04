//go:build darwin && tinygo

package core

import (
	"github.com/wago-org/wasi/internal/tinygodarwin"
	"golang.org/x/sys/unix"
)

func darwinDup(fd int) (int, error) { return tinygodarwin.Dup(fd) }
func darwinOpenat(dirfd int, path string, flags int, mode uint32) (int, error) {
	return tinygodarwin.Openat(dirfd, path, flags, mode)
}
func darwinReadlinkat(dirfd int, path string, buf []byte) (int, error) {
	return tinygodarwin.Readlinkat(dirfd, path, buf)
}
func darwinMkdirat(dirfd int, path string, mode uint32) error {
	return tinygodarwin.Mkdirat(dirfd, path, mode)
}
func darwinLinkat(oldDirfd int, oldPath string, newDirfd int, newPath string, flags int) error {
	return tinygodarwin.Linkat(oldDirfd, oldPath, newDirfd, newPath, flags)
}
func darwinUnlinkat(dirfd int, path string, flags int) error {
	return tinygodarwin.Unlinkat(dirfd, path, flags)
}
func darwinRenameat(oldDirfd int, oldPath string, newDirfd int, newPath string) error {
	return tinygodarwin.Renameat(oldDirfd, oldPath, newDirfd, newPath)
}
func darwinRenameatxNp(oldDirfd int, oldPath string, newDirfd int, newPath string, flags uint32) error {
	return tinygodarwin.RenameatxNp(oldDirfd, oldPath, newDirfd, newPath, flags)
}
func darwinSymlinkat(target string, newDirfd int, newPath string) error {
	return tinygodarwin.Symlinkat(target, newDirfd, newPath)
}
func darwinFcntlInt(fd uintptr, cmd, arg int) (int, error) {
	return tinygodarwin.FcntlInt(fd, cmd, arg)
}
func darwinPwrite(fd int, buf []byte, offset int64) (int, error) {
	return tinygodarwin.Pwrite(fd, buf, offset)
}
func darwinFstat(fd int, stat *unix.Stat_t) error { return tinygodarwin.Fstat(fd, stat) }
func darwinFcntlFstore(fd uintptr, cmd int, store *unix.Fstore_t) error {
	return tinygodarwin.FcntlFstore(fd, cmd, store)
}
func darwinSeek(fd int, offset int64, whence int) (int64, error) {
	return tinygodarwin.Seek(fd, offset, whence)
}
