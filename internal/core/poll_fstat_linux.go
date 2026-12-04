//go:build linux

package core

import "golang.org/x/sys/unix"

func pollFstat(fd int, stat *unix.Stat_t) error { return unix.Fstat(fd, stat) }
