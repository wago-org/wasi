//go:build darwin && tinygo

package tinygodarwin

/*
#include <errno.h>
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <sys/stat.h>
#include <unistd.h>

static int wago_errno(void) { return errno; }
static int wago_close(int fd) { return close(fd); }
static int wago_ftruncate(int fd, long long size) { return ftruncate(fd, size); }
static int wago_openat(int dirfd, const char *path, int flags, unsigned int mode) {
	return openat(dirfd, path, flags, mode);
}
static int wago_mkdirat(int dirfd, const char *path, unsigned int mode) {
	return mkdirat(dirfd, path, mode);
}
static int wago_unlinkat(int dirfd, const char *path, int flags) {
	return unlinkat(dirfd, path, flags);
}
static int wago_renameat(int olddirfd, const char *oldpath, int newdirfd, const char *newpath) {
	return renameat(olddirfd, oldpath, newdirfd, newpath);
}
static int wago_linkat(int olddirfd, const char *oldpath, int newdirfd, const char *newpath, int flags) {
	return linkat(olddirfd, oldpath, newdirfd, newpath, flags);
}
static long wago_readlinkat(int dirfd, const char *path, char *buf, unsigned long size) {
	return readlinkat(dirfd, path, buf, size);
}
static int wago_symlinkat(const char *target, int newdirfd, const char *newpath) {
	return symlinkat(target, newdirfd, newpath);
}
static int wago_fstatat(int dirfd, const char *path, struct stat *stat, int flags) {
	return fstatat(dirfd, path, stat, flags);
}
static int wago_utimensat(int dirfd, const char *path,
		long at_sec, long at_nsec, long mt_sec, long mt_nsec, int flags) {
	const struct timespec times[2] = {{at_sec, at_nsec}, {mt_sec, mt_nsec}};
	return utimensat(dirfd, path, times, flags);
}
static int wago_fcntl_int(int fd, int cmd, int arg) { return fcntl(fd, cmd, arg); }
static long wago_pwrite(int fd, const void *buf, unsigned long size, long long offset) {
	return pwrite(fd, buf, size, offset);
}
static int wago_fstat(int fd, struct stat *stat) { return fstat(fd, stat); }
static long long wago_lseek(int fd, long long offset, int whence) {
	return lseek(fd, offset, whence);
}
static int wago_fcntl_fstore(int fd, int cmd, fstore_t *store) {
	return fcntl(fd, cmd, store);
}
static int wago_renameatx_np(int olddirfd, const char *oldpath,
		int newdirfd, const char *newpath, unsigned int flags) {
	return renameatx_np(olddirfd, oldpath, newdirfd, newpath, flags);
}
static int wago_isatty(int fd) { return isatty(fd); }
*/
import "C"

import (
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

func pathBytes(path string) ([]byte, error) {
	if strings.IndexByte(path, 0) >= 0 {
		return nil, syscall.EINVAL
	}
	return append([]byte(path), 0), nil
}

func pathPtr(path []byte) *C.char {
	return (*C.char)(unsafe.Pointer(unsafe.SliceData(path)))
}

func errno() error { return syscall.Errno(C.wago_errno()) }

// Dup duplicates fd without using x/sys/unix's generated Darwin trampoline,
// which TinyGo does not initialize.
func Dup(fd int) (int, error) { return syscall.Dup(fd) }

// Close closes fd without using x/sys/unix's generated Darwin trampoline.
func Close(fd int) error {
	if C.wago_close(C.int(fd)) < 0 {
		return errno()
	}
	return nil
}

func Ftruncate(fd int, size int64) error {
	if C.wago_ftruncate(C.int(fd), C.longlong(size)) < 0 {
		return errno()
	}
	return nil
}

func Openat(dirfd int, path string, flags int, mode uint32) (int, error) {
	p, err := pathBytes(path)
	if err != nil {
		return -1, err
	}
	fd := int(C.wago_openat(C.int(dirfd), pathPtr(p), C.int(flags), C.uint(mode)))
	if fd < 0 {
		return -1, errno()
	}
	return fd, nil
}

func Mkdirat(dirfd int, path string, mode uint32) error {
	p, err := pathBytes(path)
	if err != nil {
		return err
	}
	if C.wago_mkdirat(C.int(dirfd), pathPtr(p), C.uint(mode)) < 0 {
		return errno()
	}
	return nil
}

func Unlinkat(dirfd int, path string, flags int) error {
	p, err := pathBytes(path)
	if err != nil {
		return err
	}
	if C.wago_unlinkat(C.int(dirfd), pathPtr(p), C.int(flags)) < 0 {
		return errno()
	}
	return nil
}

func Renameat(oldDirfd int, oldPath string, newDirfd int, newPath string) error {
	oldp, err := pathBytes(oldPath)
	if err != nil {
		return err
	}
	newp, err := pathBytes(newPath)
	if err != nil {
		return err
	}
	if C.wago_renameat(C.int(oldDirfd), pathPtr(oldp), C.int(newDirfd), pathPtr(newp)) < 0 {
		return errno()
	}
	return nil
}

func Linkat(oldDirfd int, oldPath string, newDirfd int, newPath string, flags int) error {
	oldp, err := pathBytes(oldPath)
	if err != nil {
		return err
	}
	newp, err := pathBytes(newPath)
	if err != nil {
		return err
	}
	if C.wago_linkat(C.int(oldDirfd), pathPtr(oldp), C.int(newDirfd), pathPtr(newp), C.int(flags)) < 0 {
		return errno()
	}
	return nil
}

func Readlinkat(dirfd int, path string, buf []byte) (int, error) {
	p, err := pathBytes(path)
	if err != nil {
		return 0, err
	}
	var dst *C.char
	if len(buf) != 0 {
		dst = (*C.char)(unsafe.Pointer(unsafe.SliceData(buf)))
	}
	n := int(C.wago_readlinkat(C.int(dirfd), pathPtr(p), dst, C.ulong(len(buf))))
	if n < 0 {
		return 0, errno()
	}
	return n, nil
}

func Symlinkat(target string, newDirfd int, newPath string) error {
	targetp, err := pathBytes(target)
	if err != nil {
		return err
	}
	newp, err := pathBytes(newPath)
	if err != nil {
		return err
	}
	if C.wago_symlinkat(pathPtr(targetp), C.int(newDirfd), pathPtr(newp)) < 0 {
		return errno()
	}
	return nil
}

func Fstatat(dirfd int, path string, stat *unix.Stat_t, flags int) error {
	p, err := pathBytes(path)
	if err != nil {
		return err
	}
	if C.wago_fstatat(C.int(dirfd), pathPtr(p), (*C.struct_stat)(unsafe.Pointer(stat)), C.int(flags)) < 0 {
		return errno()
	}
	return nil
}

func UtimesNanoAt(dirfd int, path string, times []unix.Timespec, flags int) error {
	if len(times) != 2 {
		return syscall.EINVAL
	}
	p, err := pathBytes(path)
	if err != nil {
		return err
	}
	if C.wago_utimensat(C.int(dirfd), pathPtr(p),
		C.long(times[0].Sec), C.long(times[0].Nsec),
		C.long(times[1].Sec), C.long(times[1].Nsec), C.int(flags)) < 0 {
		return errno()
	}
	return nil
}

func FcntlInt(fd uintptr, cmd, arg int) (int, error) {
	result := int(C.wago_fcntl_int(C.int(fd), C.int(cmd), C.int(arg)))
	if result < 0 {
		return 0, errno()
	}
	return result, nil
}

func Pwrite(fd int, buf []byte, offset int64) (int, error) {
	var data unsafe.Pointer
	if len(buf) != 0 {
		data = unsafe.Pointer(unsafe.SliceData(buf))
	}
	n := int(C.wago_pwrite(C.int(fd), data, C.ulong(len(buf)), C.longlong(offset)))
	if n < 0 {
		return 0, errno()
	}
	return n, nil
}

func Fstat(fd int, stat *unix.Stat_t) error {
	if C.wago_fstat(C.int(fd), (*C.struct_stat)(unsafe.Pointer(stat))) < 0 {
		return errno()
	}
	return nil
}

func Seek(fd int, offset int64, whence int) (int64, error) {
	result := int64(C.wago_lseek(C.int(fd), C.longlong(offset), C.int(whence)))
	if result < 0 {
		return 0, errno()
	}
	return result, nil
}

func FcntlFstore(fd uintptr, cmd int, store *unix.Fstore_t) error {
	if C.wago_fcntl_fstore(C.int(fd), C.int(cmd), (*C.fstore_t)(unsafe.Pointer(store))) < 0 {
		return errno()
	}
	return nil
}

func RenameatxNp(oldDirfd int, oldPath string, newDirfd int, newPath string, flags uint32) error {
	oldp, err := pathBytes(oldPath)
	if err != nil {
		return err
	}
	newp, err := pathBytes(newPath)
	if err != nil {
		return err
	}
	if C.wago_renameatx_np(C.int(oldDirfd), pathPtr(oldp), C.int(newDirfd), pathPtr(newp), C.uint(flags)) < 0 {
		return errno()
	}
	return nil
}

// IsTerminal reports whether fd refers to a terminal without using the
// generated Darwin ioctl trampoline that TinyGo does not initialize.
func IsTerminal(fd uintptr) bool { return C.wago_isatty(C.int(fd)) == 1 }
