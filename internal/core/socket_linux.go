package core

import "golang.org/x/sys/unix"

const socketSendFlags = unix.MSG_NOSIGNAL

func socketNoSIGPIPE(int) error { return nil }

func socketPeerEnded(fd int) bool {
	fds := [...]unix.PollFd{{Fd: int32(fd), Events: unix.POLLRDHUP}}
	_, _ = pollDescriptors(fds[:], 0)
	return fds[0].Revents&(unix.POLLRDHUP|unix.POLLHUP|unix.POLLERR) != 0
}
