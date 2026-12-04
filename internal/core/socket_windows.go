package core

import (
	"context"
	"errors"
	"os"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	winSocketAcceptConn  = 0x0002
	winSocketType        = 0x1008     // SO_TYPE
	winSocketNonblocking = 0x8004667e // FIONBIO
	winSocketPollRead    = 0x0100     // POLLRDNORM
	winSocketPollWrite   = 0x0010     // POLLWRNORM
	winSocketPollHangup  = 0x0002     // POLLHUP
	winSocketPollInvalid = 0x0004     // POLLNVAL
	winSocketMsgPartial  = 0x8000
)

var (
	winSocketDLL    = windows.NewLazySystemDLL("ws2_32.dll")
	winSocketAccept = winSocketDLL.NewProc("accept")
	winSocketIoctl  = winSocketDLL.NewProc("ioctlsocket")
	winSocketPoll   = winSocketDLL.NewProc("WSAPoll")
)

type windowsSocket struct {
	mu     sync.Mutex
	handle windows.Handle
	file   *os.File
	read   windowsSocketPoll
	write  windowsSocketPoll
}

type windowsSocketPoll struct {
	socket *windowsSocket
	events int16
}

type windowsPollFD struct {
	handle windows.Handle
	events int16
	result int16
}

func makeSocketEntry(file *os.File) (*fdEntry, error) {
	return windowsSocketEntry(windows.Handle(file.Fd()), file)
}

func openSocketHandle(open SocketHandleOpener) (*fdEntry, error) {
	raw, err := takeSocketHandle(open)
	if err != nil {
		return nil, err
	}
	handle := windows.Handle(raw)
	entry, err := windowsSocketEntry(handle, nil)
	if err != nil {
		_ = windows.Closesocket(handle)
	}
	return entry, err
}

func windowsSocketEntry(fd windows.Handle, file *os.File) (*fdEntry, error) {
	defer runtime.KeepAlive(file)
	kind, err := windows.GetsockoptInt(fd, windows.SOL_SOCKET, winSocketType)
	if err != nil {
		return nil, err
	}
	socket := &windowsSocket{handle: fd, file: file}
	entry := &fdEntry{file: file, socket: socket, rights: socketRights}
	switch kind {
	case windows.SOCK_DGRAM:
		entry.socketType = filetypeSocketDgram
	case windows.SOCK_STREAM:
		entry.socketType = filetypeSocketStream
		listening, err := windows.GetsockoptInt(fd, windows.SOL_SOCKET, winSocketAcceptConn)
		if err != nil {
			return nil, err
		}
		if listening != 0 {
			entry.rights |= rightSockAccept
			entry.inheriting = socketRights
		}
	default:
		return nil, windows.WSAEOPNOTSUPP
	}
	if err := windows.SetHandleInformation(fd, windows.HANDLE_FLAG_INHERIT, 0); err != nil {
		return nil, err
	}
	nonblocking := uint32(1)
	if result, _, err := winSocketIoctl.Call(uintptr(fd), winSocketNonblocking, uintptr(unsafe.Pointer(&nonblocking))); int32(result) != 0 {
		return nil, err
	}
	socket.read = windowsSocketPoll{socket: socket, events: winSocketPollRead}
	socket.write = windowsSocketPoll{socket: socket, events: winSocketPollWrite}
	return entry, nil
}

func (s *windowsSocket) withHandle(op func(windows.Handle) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.handle == windows.InvalidHandle {
		return os.ErrClosed
	}
	err := op(s.handle)
	runtime.KeepAlive(s.file)
	return err
}

func (s *windowsSocket) Close() error {
	s.mu.Lock()
	fd, file := s.handle, s.file
	s.handle, s.file = windows.InvalidHandle, nil
	s.mu.Unlock()
	if fd == windows.InvalidHandle {
		return os.ErrClosed
	}
	if file != nil {
		return file.Close()
	}
	return windows.Closesocket(fd)
}

func (s *windowsSocket) poll(typ byte) Pollable {
	if typ == 2 {
		return &s.write
	}
	return &s.read
}

func (p *windowsSocketPoll) poll(timeout uintptr) (int16, error) {
	var fd windowsPollFD
	err := p.socket.withHandle(func(handle windows.Handle) error {
		fd = windowsPollFD{handle: handle, events: p.events}
		result, _, err := winSocketPoll.Call(uintptr(unsafe.Pointer(&fd)), 1, timeout)
		if int32(result) < 0 {
			return err
		}
		if fd.result&winSocketPollInvalid != 0 {
			return os.ErrClosed
		}
		return nil
	})
	return fd.result, err
}

func (p *windowsSocketPoll) Ready() bool {
	events, err := p.poll(0)
	return events != 0 || err != nil
}

func (p *windowsSocketPoll) Wait(ctx context.Context) error {
	for ctx.Err() == nil {
		pause := 10 * time.Millisecond
		if deadline, ok := ctx.Deadline(); ok {
			pause = min(pause, time.Until(deadline))
			if pause <= 0 {
				return context.DeadlineExceeded
			}
		}
		events, err := p.poll(uintptr((pause + time.Millisecond - 1) / time.Millisecond))
		if err == windows.WSAEINTR {
			continue
		}
		if events != 0 || err != nil {
			return err
		}
	}
	return ctx.Err()
}

func socketPollIO(ctx context.Context, entry *fdEntry, poller *windowsSocketPoll, op func(windows.Handle) error) error {
	for ctx.Err() == nil {
		err := poller.socket.withHandle(op)
		if err == windows.WSAEINTR {
			continue
		}
		if err != windows.WSAEWOULDBLOCK || entry.flags&socketNonblock != 0 {
			return err
		}
		if err := poller.Wait(ctx); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func socketAccept(ctx context.Context, entry *fdEntry) (*fdEntry, error) {
	var accepted windows.Handle
	s := entry.socket.(*windowsSocket)
	err := socketPollIO(ctx, entry, &s.read, func(fd windows.Handle) error {
		result, _, err := winSocketAccept.Call(uintptr(fd), 0, 0)
		accepted = windows.Handle(result)
		if accepted != windows.InvalidHandle {
			return nil
		}
		// An abandoned pending connection should not fail the listener.
		if err == windows.WSAECONNABORTED || err == windows.WSAECONNRESET {
			return windows.WSAEINTR
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	out, err := windowsSocketEntry(accepted, nil)
	if err != nil {
		_ = windows.Closesocket(accepted)
	}
	return out, err
}

func socketReceive(ctx context.Context, entry *fdEntry, bufs [][]byte, peek bool) (int, uint16, error) {
	var inline [8]windows.WSABuf
	list := makeWindowsSocketBuffers(inline[:], bufs)
	var n, flags uint32
	s := entry.socket.(*windowsSocket)
	err := socketPollIO(ctx, entry, &s.read, func(fd windows.Handle) error {
		flags = 0
		if peek {
			flags = windows.MSG_PEEK
		}
		n = 0
		return windows.WSARecv(fd, &list[0], uint32(len(list)), &n, &flags, nil, nil)
	})
	runtime.KeepAlive(bufs)
	if entry.socketType == filetypeSocketDgram {
		switch {
		case err == windows.WSAEMSGSIZE:
			// Winsock filled the buffers with the start of the datagram.
			size := 0
			for _, buf := range bufs {
				size += len(buf)
			}
			return size, socketTrunc, nil
		case err == nil && flags&winSocketMsgPartial != 0:
			return int(n), socketTrunc, nil
		}
	}
	return int(n), 0, err
}

func socketReadHangup(entry *fdEntry) bool {
	events, err := entry.socket.(*windowsSocket).read.poll(0)
	return events&winSocketPollHangup != 0 || err != nil
}

func socketSend(ctx context.Context, entry *fdEntry, bufs [][]byte) (int, error) {
	var inline [8]windows.WSABuf
	list := makeWindowsSocketBuffers(inline[:], bufs)
	var sent uint32
	s := entry.socket.(*windowsSocket)
	err := socketPollIO(ctx, entry, &s.write, func(fd windows.Handle) error {
		sent = 0
		return windows.WSASend(fd, &list[0], uint32(len(list)), &sent, 0, nil, nil)
	})
	runtime.KeepAlive(bufs)
	return int(sent), err
}

func makeWindowsSocketBuffers(list []windows.WSABuf, bufs [][]byte) []windows.WSABuf {
	size := max(1, len(bufs))
	if size > cap(list) {
		list = make([]windows.WSABuf, size)
	}
	list = list[:size]
	for i, data := range bufs {
		list[i] = windows.WSABuf{Len: uint32(len(data)), Buf: unsafe.SliceData(data)}
	}
	return list
}

func socketShutdown(entry *fdEntry, flags uint16) error {
	return entry.socket.(*windowsSocket).withHandle(func(fd windows.Handle) error {
		return windows.Shutdown(fd, int(flags-1))
	})
}

func socketErrno(err error) uint64 {
	switch {
	case errors.Is(err, context.Canceled):
		return 11
	case errors.Is(err, context.DeadlineExceeded):
		return 73
	case errors.Is(err, os.ErrClosed):
		return wasiEBadf
	}
	switch err {
	case windows.WSAEACCES:
		return wasiEAcces
	case windows.WSAEWOULDBLOCK:
		return wasiEAgain
	case windows.WSAEINTR:
		return wasiEIntr
	case windows.WSAETIMEDOUT:
		return 73
	case windows.WSAECONNABORTED:
		return 13
	case windows.WSAECONNREFUSED:
		return 14
	case windows.WSAECONNRESET:
		return 15
	case windows.WSAEDESTADDRREQ:
		return 17
	case windows.WSAEMSGSIZE:
		return 35
	case windows.WSAENOTCONN:
		return 53
	case windows.WSAENOTSOCK:
		return wasiENotsock
	case windows.WSAESHUTDOWN:
		return wasiEPipe
	case windows.WSAEOPNOTSUPP:
		return wasiENotsup
	case windows.WSAENOBUFS:
		return wasiENomem
	case windows.WSAEINVAL:
		return wasiEInval
	default:
		return errno(err)
	}
}
