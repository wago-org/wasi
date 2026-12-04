//go:build darwin && !tinygo

package core

import "golang.org/x/sys/unix"

func darwinDup(fd int) (int, error) { return unix.Dup(fd) }
func darwinOpenat(dirfd int, path string, flags int, mode uint32) (int, error) {
	return unix.Openat(dirfd, path, flags, mode)
}
func darwinReadlinkat(dirfd int, path string, buf []byte) (int, error) {
	return unix.Readlinkat(dirfd, path, buf)
}
func darwinMkdirat(dirfd int, path string, mode uint32) error {
	return unix.Mkdirat(dirfd, path, mode)
}
func darwinLinkat(oldDirfd int, oldPath string, newDirfd int, newPath string, flags int) error {
	return unix.Linkat(oldDirfd, oldPath, newDirfd, newPath, flags)
}
func darwinUnlinkat(dirfd int, path string, flags int) error {
	return unix.Unlinkat(dirfd, path, flags)
}
func darwinRenameat(oldDirfd int, oldPath string, newDirfd int, newPath string) error {
	return unix.Renameat(oldDirfd, oldPath, newDirfd, newPath)
}
func darwinRenameatxNp(oldDirfd int, oldPath string, newDirfd int, newPath string, flags uint32) error {
	return unix.RenameatxNp(oldDirfd, oldPath, newDirfd, newPath, flags)
}
func darwinSymlinkat(target string, newDirfd int, newPath string) error {
	return unix.Symlinkat(target, newDirfd, newPath)
}
func darwinFcntlInt(fd uintptr, cmd, arg int) (int, error) { return unix.FcntlInt(fd, cmd, arg) }
func darwinPwrite(fd int, buf []byte, offset int64) (int, error) {
	return unix.Pwrite(fd, buf, offset)
}
func darwinFstat(fd int, stat *unix.Stat_t) error { return unix.Fstat(fd, stat) }
func darwinFcntlFstore(fd uintptr, cmd int, store *unix.Fstore_t) error {
	return unix.FcntlFstore(fd, cmd, store)
}
func darwinSeek(fd int, offset int64, whence int) (int64, error) {
	return unix.Seek(fd, offset, whence)
}
