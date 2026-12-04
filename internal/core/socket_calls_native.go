//go:build linux || (darwin && !tinygo)

package core

import "golang.org/x/sys/unix"

func socketGetOption(fd, level, name int) (int, error) {
	return unix.GetsockoptInt(fd, level, name)
}
func socketSetNonblock(fd int, enabled bool) error { return unix.SetNonblock(fd, enabled) }
func socketAcceptFD(fd int) (int, unix.Sockaddr, error) {
	return unix.Accept(fd)
}
func socketCloseOnExec(fd int) error {
	_, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, unix.FD_CLOEXEC)
	return err
}
func closeSocketFD(fd int) error { return unix.Close(fd) }
func socketRecvBuffers(fd int, bufs [][]byte, flags int, _ bool) (int, int, error) {
	n, _, received, _, err := unix.RecvmsgBuffers(fd, bufs, nil, flags)
	return n, received, err
}
func socketSendBuffers(fd int, bufs [][]byte, flags int) (int, error) {
	return unix.SendmsgBuffers(fd, bufs, nil, nil, flags)
}
func socketShutdownFD(fd, how int) error { return unix.Shutdown(fd, how) }
