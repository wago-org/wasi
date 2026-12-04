//go:build darwin && tinygo

package socketnet

import (
	"github.com/wago-org/wasi/internal/tinygodarwin"
	"golang.org/x/sys/unix"
)

func socketOpen(domain, kind, protocol int) (int, error) {
	return tinygodarwin.Socket(domain, kind, protocol)
}
func socketCloseOnExec(fd int) error               { return tinygodarwin.CloseOnExec(fd) }
func socketSetNonblock(fd int, enabled bool) error { return tinygodarwin.SetNonblock(fd, enabled) }
func socketSetOption(fd, level, name, value int) error {
	return tinygodarwin.SetsockoptInt(fd, level, name, value)
}
func socketGetOption(fd, level, name int) (int, error) {
	return tinygodarwin.GetsockoptInt(fd, level, name)
}
func socketBind(fd int, addr unix.Sockaddr) error     { return tinygodarwin.Bind(fd, addr) }
func socketConnect(fd int, addr unix.Sockaddr) error  { return tinygodarwin.Connect(fd, addr) }
func socketName(fd int) (unix.Sockaddr, error)        { return tinygodarwin.Getsockname(fd) }
func socketPeerName(fd int) (unix.Sockaddr, error)    { return tinygodarwin.Getpeername(fd) }
func socketListen(fd, backlog int) error              { return tinygodarwin.Listen(fd, backlog) }
func socketAccept(fd int) (int, unix.Sockaddr, error) { return tinygodarwin.Accept(fd) }
func socketPoll(fd int, events int16, timeout int) (int16, error) {
	return tinygodarwin.Poll(fd, events, timeout)
}
func socketRead(fd int, buf []byte) (int, error) { return tinygodarwin.ReadSocket(fd, buf) }
func socketSend(fd int, buf []byte, flags int) (int, error) {
	return tinygodarwin.SendSocket(fd, buf, flags)
}
func socketShutdown(fd, how int) error { return tinygodarwin.Shutdown(fd, how) }
func socketRecvFrom(fd int, buf []byte, flags int) (int, unix.Sockaddr, error) {
	return tinygodarwin.Recvfrom(fd, buf, flags)
}
func socketSendTo(fd int, buf []byte, flags int, addr unix.Sockaddr) error {
	return tinygodarwin.Sendto(fd, buf, flags, addr)
}
