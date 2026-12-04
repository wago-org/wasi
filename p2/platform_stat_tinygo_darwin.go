//go:build darwin && tinygo

package p2

import (
	"github.com/wago-org/wasi/internal/tinygodarwin"
	sysunix "golang.org/x/sys/unix"
)

func platformFstatat(dirfd int, path string, stat *sysunix.Stat_t, flags int) error {
	return tinygodarwin.Fstatat(dirfd, path, stat, flags)
}
