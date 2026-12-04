//go:build linux || (darwin && !tinygo)

package socketnet

import "golang.org/x/sys/unix"

func closeSocket(fd int) error { return unix.Close(fd) }
