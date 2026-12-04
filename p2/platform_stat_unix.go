//go:build linux || (darwin && !tinygo)

package p2

import sysunix "golang.org/x/sys/unix"

func platformFstatat(dirfd int, path string, stat *sysunix.Stat_t, flags int) error {
	return sysunix.Fstatat(dirfd, path, stat, flags)
}
