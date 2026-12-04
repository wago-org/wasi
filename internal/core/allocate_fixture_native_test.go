//go:build darwin && !tinygo

package core

import "golang.org/x/sys/unix"

func allocateStatHost(fd int, stat *unix.Stat_t) error { return unix.Fstat(fd, stat) }
func allocateReserveHost(fd uintptr, store *unix.Fstore_t) error {
	return unix.FcntlFstore(fd, unix.F_PREALLOCATE, store)
}
