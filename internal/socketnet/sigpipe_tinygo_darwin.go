//go:build tinygo && darwin

package socketnet

import (
	"golang.org/x/sys/unix"
)

const sendFlags = 0

func suppressSIGPIPE(fd int) error {
	return socketSetOption(fd, unix.SOL_SOCKET, unix.SO_NOSIGPIPE, 1)
}
