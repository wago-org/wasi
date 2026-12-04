//go:build darwin && tinygo

package filetimes

/*
#include <errno.h>
#include <sys/stat.h>
#include <time.h>

static int wasi_futimens(int fd, long at_sec, long at_nsec, long mt_sec, long mt_nsec) {
	const struct timespec times[2] = {{at_sec, at_nsec}, {mt_sec, mt_nsec}};
	return futimens(fd, times) == 0 ? 0 : errno;
}
*/
import "C"

import (
	"os"
	"runtime"
	"time"

	"golang.org/x/sys/unix"
)

func SetFile(f *os.File, atime, mtime time.Time) error {
	at, err := unix.TimeToTimespec(atime)
	if err != nil {
		return unix.EOVERFLOW
	}
	mt, err := unix.TimeToTimespec(mtime)
	if err != nil {
		return unix.EOVERFLOW
	}
	errno := C.wasi_futimens(C.int(f.Fd()), C.long(at.Sec), C.long(at.Nsec), C.long(mt.Sec), C.long(mt.Nsec))
	runtime.KeepAlive(f)
	if errno != 0 {
		return unix.Errno(errno)
	}
	return nil
}
