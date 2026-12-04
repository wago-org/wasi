//go:build darwin && tinygo

package core

import (
	"github.com/wago-org/wasi/internal/tinygodarwin"
	"golang.org/x/sys/unix"
)

func socketGetOption(fd, level, name int) (int, error) {
	return tinygodarwin.GetsockoptInt(fd, level, name)
}
func socketSetNonblock(fd int, enabled bool) error { return tinygodarwin.SetNonblock(fd, enabled) }
func socketAcceptFD(fd int) (int, unix.Sockaddr, error) {
	return tinygodarwin.Accept(fd)
}
func socketCloseOnExec(fd int) error { return tinygodarwin.CloseOnExec(fd) }
func closeSocketFD(fd int) error     { return tinygodarwin.Close(fd) }

func socketRecvBuffers(fd int, bufs [][]byte, flags int, datagram bool) (int, int, error) {
	size := 0
	for _, buf := range bufs {
		size += len(buf)
	}
	var flat []byte
	if len(bufs) == 1 {
		flat = bufs[0]
	} else {
		flat = make([]byte, size)
	}
	if datagram {
		flags |= unix.MSG_TRUNC
	}
	n, _, err := tinygodarwin.Recvfrom(fd, flat, flags)
	if err != nil {
		return 0, 0, err
	}
	received := 0
	if n > size {
		n = size
		received = unix.MSG_TRUNC
	}
	if len(bufs) > 1 {
		copied := 0
		for _, buf := range bufs {
			copied += copy(buf, flat[copied:n])
			if copied == n {
				break
			}
		}
	}
	return n, received, nil
}

func socketSendBuffers(fd int, bufs [][]byte, flags int) (int, error) {
	if len(bufs) == 1 {
		return tinygodarwin.SendSocket(fd, bufs[0], flags)
	}
	size := 0
	for _, buf := range bufs {
		size += len(buf)
	}
	flat := make([]byte, 0, size)
	for _, buf := range bufs {
		flat = append(flat, buf...)
	}
	return tinygodarwin.SendSocket(fd, flat, flags)
}

func socketShutdownFD(fd, how int) error { return tinygodarwin.Shutdown(fd, how) }
