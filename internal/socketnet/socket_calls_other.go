//go:build linux || (darwin && !tinygo)

package socketnet

import "golang.org/x/sys/unix"

func socketOpen(domain, kind, protocol int) (int, error) { return unix.Socket(domain, kind, protocol) }
func socketCloseOnExec(fd int) error                     { unix.CloseOnExec(fd); return nil }
func socketSetNonblock(fd int, enabled bool) error       { return unix.SetNonblock(fd, enabled) }
func socketSetOption(fd, level, name, value int) error {
	return unix.SetsockoptInt(fd, level, name, value)
}
func socketGetOption(fd, level, name int) (int, error) { return unix.GetsockoptInt(fd, level, name) }
func socketBind(fd int, addr unix.Sockaddr) error      { return unix.Bind(fd, addr) }
func socketConnect(fd int, addr unix.Sockaddr) error   { return unix.Connect(fd, addr) }
func socketName(fd int) (unix.Sockaddr, error)         { return unix.Getsockname(fd) }
func socketPeerName(fd int) (unix.Sockaddr, error)     { return unix.Getpeername(fd) }
func socketListen(fd, backlog int) error               { return unix.Listen(fd, backlog) }
func socketAccept(fd int) (int, unix.Sockaddr, error)  { return unix.Accept(fd) }
func socketPoll(fd int, events int16, timeout int) (int16, error) {
	fds := [...]unix.PollFd{{Fd: int32(fd), Events: events}}
	_, err := unix.Poll(fds[:], timeout)
	return fds[0].Revents, err
}
func socketRead(fd int, buf []byte) (int, error) { return unix.Read(fd, buf) }
func socketSend(fd int, buf []byte, flags int) (int, error) {
	return unix.SendmsgN(fd, buf, nil, nil, flags)
}
func socketShutdown(fd, how int) error { return unix.Shutdown(fd, how) }
func socketRecvFrom(fd int, buf []byte, flags int) (int, unix.Sockaddr, error) {
	return unix.Recvfrom(fd, buf, flags)
}
func socketSendTo(fd int, buf []byte, flags int, addr unix.Sockaddr) error {
	return unix.Sendto(fd, buf, flags, addr)
}
