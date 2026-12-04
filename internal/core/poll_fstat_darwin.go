//go:build darwin

package core

import "golang.org/x/sys/unix"

func pollFstat(fd int, stat *unix.Stat_t) error { return darwinFstat(fd, stat) }
