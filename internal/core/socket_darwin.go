//go:build darwin && !tinygo

package core

import "golang.org/x/sys/unix"

const socketSendFlags = 0

func socketNoSIGPIPE(fd int) error {
	return unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_NOSIGPIPE, 1)
}

func socketPeerEnded(fd int) bool {
	queue, err := unix.Kqueue()
	if err != nil {
		return false
	}
	defer unix.Close(queue)
	changes := [...]unix.Kevent_t{{Ident: uint64(fd), Filter: unix.EVFILT_READ, Flags: unix.EV_ADD}}
	events := [1]unix.Kevent_t{}
	timeout := unix.Timespec{}
	count, err := unix.Kevent(queue, changes[:], events[:], &timeout)
	return err == nil && count != 0 && events[0].Flags&unix.EV_EOF != 0
}
