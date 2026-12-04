//go:build darwin || linux

package core

import (
	"context"
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func openSocketHandle(open SocketHandleOpener) (*fdEntry, error) {
	raw, err := takeSocketHandle(open)
	if err != nil {
		return nil, err
	}
	if raw > 1<<31-1 {
		return nil, unix.EBADF
	}
	if err := socketCloseOnExec(int(raw)); err != nil {
		_ = closeSocketFD(int(raw))
		return nil, err
	}
	return openSocketEntry(func() (*os.File, error) { return os.NewFile(raw, "wasi socket"), nil })
}

func makeSocketEntry(file *os.File) (*fdEntry, error) {
	var opErr error
	entry := &fdEntry{file: file, rights: socketRights}
	if err := controlHostFD(file, func(fd uintptr) {
		socketType, err := socketGetOption(int(fd), unix.SOL_SOCKET, unix.SO_TYPE)
		if err != nil {
			opErr = err
			return
		}
		switch socketType {
		case unix.SOCK_DGRAM:
			entry.socketType = filetypeSocketDgram
		case unix.SOCK_STREAM:
			entry.socketType = filetypeSocketStream
			listening, err := socketGetOption(int(fd), unix.SOL_SOCKET, unix.SO_ACCEPTCONN)
			if err != nil && err != unix.ENOPROTOOPT {
				opErr = err
				return
			}
			// Some Darwin releases do not expose SO_ACCEPTCONN. The kernel
			// still rejects accept on descriptors that are not listeners.
			if listening != 0 || err == unix.ENOPROTOOPT {
				entry.rights |= rightSockAccept
				entry.inheriting = socketRights
			}
		default:
			opErr = unix.ENOTSUP
			return
		}
		opErr = socketSetNonblock(int(fd), true)
		if opErr == nil {
			opErr = socketNoSIGPIPE(int(fd))
		}
	}); err != nil {
		return nil, err
	}
	if opErr != nil {
		return nil, opErr
	}
	return entry, nil
}

func socketAccept(ctx context.Context, entry *fdEntry) (*fdEntry, error) {
	var fd int
	err := socketPollIO(ctx, entry, unix.POLLIN, func(listener int) error {
		var err error
		fd, _, err = socketAcceptFD(listener)
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := socketCloseOnExec(fd); err != nil {
		_ = closeSocketFD(fd)
		return nil, err
	}
	file := os.NewFile(uintptr(fd), "wasi socket")
	accepted, err := makeSocketEntry(file)
	if err != nil {
		_ = file.Close()
	}
	return accepted, err
}

func socketReceive(ctx context.Context, entry *fdEntry, bufs [][]byte, peek bool) (int, uint16, error) {
	hostFlags := 0
	if peek {
		hostFlags = unix.MSG_PEEK
	}
	var n, received int
	err := socketPollIO(ctx, entry, unix.POLLIN, func(fd int) error {
		var err error
		n, received, err = socketRecvBuffers(fd, bufs, hostFlags, entry.socketType == filetypeSocketDgram)
		return err
	})
	if received&unix.MSG_TRUNC != 0 {
		return n, socketTrunc, err
	}
	return n, 0, err
}

func socketReadHangup(entry *fdEntry) bool {
	closed := false
	err := controlHostFD(entry.file, func(fd uintptr) {
		closed = socketPeerEnded(int(fd))
	})
	return err != nil || closed
}

func socketSend(ctx context.Context, entry *fdEntry, bufs [][]byte) (int, error) {
	var n int
	err := socketPollIO(ctx, entry, unix.POLLOUT, func(fd int) error {
		var err error
		n, err = socketSendBuffers(fd, bufs, socketSendFlags)
		return err
	})
	return n, err
}

func socketShutdown(entry *fdEntry, flags uint16) error {
	how := int(flags - 1) // WASI flags 1, 2 and 3 map to SHUT_RD, SHUT_WR and SHUT_RDWR.
	var opErr error
	if err := controlHostFD(entry.file, func(fd uintptr) {
		opErr = socketShutdownFD(int(fd), how)
	}); err != nil {
		return err
	}
	return opErr
}

func socketPollIO(ctx context.Context, entry *fdEntry, events int16, op func(int) error) error {
	var opErr error
	for ctx.Err() == nil {
		if err := controlHostFD(entry.file, func(fd uintptr) {
			opErr = op(int(fd))
		}); err != nil {
			return err
		}
		if opErr == unix.EINTR {
			continue
		}
		if opErr != unix.EAGAIN || entry.flags&socketNonblock != 0 {
			return opErr
		}
		if err := controlHostFD(entry.file, func(fd uintptr) {
			fds := [...]unix.PollFd{{Fd: int32(fd), Events: events}}
			_, opErr = pollDescriptors(fds[:], 10)
		}); err != nil {
			return err
		}
		if opErr != nil && opErr != unix.EINTR {
			return opErr
		}
	}
	return ctx.Err()
}

func socketErrno(err error) uint64 {
	switch {
	case errors.Is(err, context.Canceled):
		return 11
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, unix.ETIMEDOUT):
		return 73
	case errors.Is(err, unix.ECONNABORTED):
		return 13
	case errors.Is(err, unix.ECONNRESET):
		return 15
	case errors.Is(err, unix.EMSGSIZE):
		return 35
	case errors.Is(err, unix.EDESTADDRREQ):
		return 17
	case errors.Is(err, unix.ENOTCONN):
		return 53
	case errors.Is(err, unix.ENOTSOCK):
		return wasiENotsock
	case errors.Is(err, unix.ENOTSUP):
		return wasiENotsup
	default:
		return errno(err)
	}
}
