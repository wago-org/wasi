//go:build darwin && tinygo

package core

import (
	"github.com/wago-org/wasi/internal/tinygodarwin"
	"golang.org/x/sys/unix"
)

const socketSendFlags = 0

func socketNoSIGPIPE(fd int) error {
	return tinygodarwin.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_NOSIGPIPE, 1)
}

func socketPeerEnded(fd int) bool {
	revents, err := tinygodarwin.Poll(fd, unix.POLLIN, 0)
	return err == nil && revents&(unix.POLLHUP|unix.POLLERR) != 0
}
