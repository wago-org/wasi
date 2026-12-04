//go:build darwin && tinygo

package core

import (
	"github.com/wago-org/wasi/internal/tinygodarwin"
	"golang.org/x/sys/unix"
)

func allocateStatHost(fd int, stat *unix.Stat_t) error { return tinygodarwin.Fstat(fd, stat) }
func allocateReserveHost(fd uintptr, store *unix.Fstore_t) error {
	return tinygodarwin.FcntlFstore(fd, unix.F_PREALLOCATE, store)
}
