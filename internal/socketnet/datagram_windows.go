package socketnet

import (
	"context"
	"math/bits"
	"net"
	"net/netip"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	winsock           = windows.NewLazySystemDLL("ws2_32.dll")
	wsaPoll           = winsock.NewProc("WSAPoll")
	socketIoctl       = winsock.NewProc("ioctlsocket")
	socketConnectProc = winsock.NewProc("connect")
)

func (c *UDPConn) SetUDPPeer(peer netip.AddrPort) (netip.AddrPort, error) {
	var local netip.AddrPort
	err := c.withFD(func(fd int) error {
		if peer.IsValid() {
			address, err := windowsSockaddr(peer)
			if err != nil {
				return err
			}
			if err := windows.Connect(windows.Handle(fd), address); err != nil {
				return normalizeWinsock(err)
			}
		} else {
			// Pass a zeroed address with space for the socket's full address
			// structure. A sockaddr_in-sized buffer is too short for IPv6.
			var address windows.RawSockaddrAny
			size := unsafe.Sizeof(windows.RawSockaddrInet6{})
			if c.local.Addr().Is4() {
				size = unsafe.Sizeof(windows.RawSockaddrInet4{})
			}
			result, _, err := socketConnectProc.Call(uintptr(fd), uintptr(unsafe.Pointer(&address)), size)
			if int32(result) != 0 {
				return normalizeWinsock(err)
			}
		}
		addr, err := socketName(fd)
		if err != nil {
			return normalizeWinsock(err)
		}
		local = windowsAddrPort(addr)
		c.local = local
		return nil
	})
	return local, err
}

const (
	nonblockingSocket = 0x8004667e // FIONBIO
	pollReadNormal    = 0x0100
	pollWriteNormal   = 0x0010
	messagePartial    = 0x8000
)

type windowsPollFD struct {
	socket windows.Handle
	events int16
	result int16
}

func socketRecvFrom(fd int, buf []byte, flags int) (int, socketAddress, error) {
	buffer := windows.WSABuf{Len: uint32(min(len(buf), 1<<31-1)), Buf: unsafe.SliceData(buf)}
	var count uint32
	resultFlags := uint32(flags)
	var raw windows.RawSockaddrAny
	size := int32(unsafe.Sizeof(raw))
	err := windows.WSARecvFrom(windows.Handle(fd), &buffer, 1, &count, &resultFlags, &raw, &size, nil, nil)
	if err != nil {
		return 0, nil, normalizeWinsock(err)
	}
	if resultFlags&messagePartial != 0 {
		return 0, nil, syscall.EMSGSIZE
	}
	addr, err := raw.Sockaddr()
	return int(count), addr, err
}

func (c *UDPConn) TryReceive(buf []byte) (n int, from netip.AddrPort, err error) {
	err = c.withFD(func(fd int) error {
		var addr socketAddress
		n, addr, err = socketRecvFrom(fd, buf, 0)
		from = windowsAddrPort(addr)
		return err
	})
	return n, from, err
}

func socketSendTo(fd int, buf []byte, flags int, addr socketAddress) error {
	buffer := windows.WSABuf{Len: uint32(min(len(buf), 1<<31-1)), Buf: unsafe.SliceData(buf)}
	var sent uint32
	// Use a full sockaddr buffer so the pointer passed to WSASendTo is valid
	// under checkptr, even when the address itself uses the smaller IPv4 type.
	var storage windows.RawSockaddrAny
	var raw *windows.RawSockaddrAny
	var size int32
	switch address := addr.(type) {
	case nil:
	case *windows.SockaddrInet4:
		*(*windows.RawSockaddrInet4)(unsafe.Pointer(&storage)) = windows.RawSockaddrInet4{
			Family: windows.AF_INET, Port: bits.ReverseBytes16(uint16(address.Port)), Addr: address.Addr,
		}
		raw, size = &storage, int32(unsafe.Sizeof(windows.RawSockaddrInet4{}))
	case *windows.SockaddrInet6:
		*(*windows.RawSockaddrInet6)(unsafe.Pointer(&storage)) = windows.RawSockaddrInet6{
			Family: windows.AF_INET6, Port: bits.ReverseBytes16(uint16(address.Port)), Addr: address.Addr, Scope_id: address.ZoneId,
		}
		raw, size = &storage, int32(unsafe.Sizeof(windows.RawSockaddrInet6{}))
	default:
		return syscall.EAFNOSUPPORT
	}
	err := windows.WSASendTo(windows.Handle(fd), &buffer, 1, &sent, uint32(flags), raw, size, nil, nil)
	if err != nil {
		return normalizeWinsock(err)
	}
	if int(sent) != len(buf) {
		return syscall.EMSGSIZE
	}
	return nil
}

func (c *UDPConn) TrySend(buf []byte, addr netip.AddrPort) error {
	var destination windows.Sockaddr
	if addr.IsValid() {
		var err error
		destination, err = windowsSockaddr(addr)
		if err != nil {
			return err
		}
	}
	return c.withFD(func(fd int) error {
		return socketSendTo(fd, buf, 0, destination)
	})
}

func (c *UDPConn) DatagramReady(write bool) bool {
	ready, err := c.pollDatagram(write, 0)
	return ready || err != nil
}

func (c *UDPConn) WaitDatagram(ctx context.Context, write bool) error {
	for ctx.Err() == nil {
		timeout := 10 * time.Millisecond
		if deadline, ok := ctx.Deadline(); ok {
			timeout = min(timeout, time.Until(deadline))
			if timeout <= 0 {
				return context.DeadlineExceeded
			}
		}
		ready, err := c.pollDatagram(write, timeToMilliseconds(timeout))
		if err == syscall.EINTR {
			continue
		}
		if ready || err != nil {
			return nil
		}
	}
	return ctx.Err()
}

func timeToMilliseconds(timeout time.Duration) int {
	return int((timeout + time.Millisecond - 1) / time.Millisecond)
}

func (c *UDPConn) pollDatagram(write bool, timeout int) (bool, error) {
	events := int16(pollReadNormal)
	if write {
		events = pollWriteNormal
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return false, net.ErrClosed
	}
	c.polls.Add(1)
	c.mu.Unlock()
	defer c.polls.Done()
	result, err := socketPoll(c.fd, events, timeout)
	return result != 0, err
}

func (c *UDPConn) BufferSize(write bool) (int, error) {
	opt := windows.SO_RCVBUF
	if write {
		opt = windows.SO_SNDBUF
	}
	var size int
	err := c.withFD(func(fd int) error {
		var err error
		size, err = socketGetOption(fd, socketLevel, opt)
		return err
	})
	return size, err
}

func windowsSockaddr(addr netip.AddrPort) (windows.Sockaddr, error) {
	ip := addr.Addr()
	if ip.Is4() {
		return &windows.SockaddrInet4{Addr: ip.As4(), Port: int(addr.Port())}, nil
	}
	if !ip.Is6() {
		return nil, syscall.EAFNOSUPPORT
	}
	zone, err := IPv6ScopeID(ip.Zone())
	if err != nil {
		return nil, err
	}
	return &windows.SockaddrInet6{Addr: ip.As16(), Port: int(addr.Port()), ZoneId: zone}, nil
}

func windowsAddrPort(addr windows.Sockaddr) netip.AddrPort {
	switch addr := addr.(type) {
	case *windows.SockaddrInet4:
		return netip.AddrPortFrom(netip.AddrFrom4(addr.Addr), uint16(addr.Port))
	case *windows.SockaddrInet6:
		ip := netip.AddrFrom16(addr.Addr)
		if addr.ZoneId != 0 {
			ip = ip.WithZone(strconv.FormatUint(uint64(addr.ZoneId), 10))
		}
		return netip.AddrPortFrom(ip, uint16(addr.Port))
	default:
		return netip.AddrPort{}
	}
}

func normalizeWinsock(err error) error {
	switch err {
	case windows.WSAEINTR:
		return syscall.EINTR
	case windows.WSAEWOULDBLOCK:
		return syscall.EAGAIN
	case windows.WSAEACCES:
		return syscall.EACCES
	case windows.WSAEOPNOTSUPP, windows.WSAEPROTONOSUPPORT:
		return syscall.ENOTSUP
	case windows.WSAENOPROTOOPT:
		return syscall.ENOPROTOOPT
	case windows.WSAENOBUFS:
		return syscall.ENOBUFS
	case windows.WSAEADDRINUSE:
		return syscall.EADDRINUSE
	case windows.WSAEADDRNOTAVAIL:
		return syscall.EADDRNOTAVAIL
	case windows.WSAEAFNOSUPPORT:
		return syscall.EAFNOSUPPORT
	case windows.WSAECONNREFUSED:
		return syscall.ECONNREFUSED
	case windows.WSAECONNABORTED:
		return syscall.ECONNABORTED
	case windows.WSAECONNRESET:
		return syscall.ECONNRESET
	case windows.WSAETIMEDOUT:
		return syscall.ETIMEDOUT
	case windows.WSAEMSGSIZE:
		return syscall.EMSGSIZE
	case windows.WSAENETUNREACH:
		return syscall.ENETUNREACH
	case windows.WSAEHOSTUNREACH, windows.WSAEHOSTDOWN:
		return syscall.EHOSTUNREACH
	case windows.WSAEINVAL:
		return syscall.EINVAL
	case windows.WSAENOTCONN:
		return syscall.ENOTCONN
	case windows.WSAESHUTDOWN:
		return syscall.EPIPE
	case windows.WSAEMFILE:
		return syscall.EMFILE
	case windows.WSAENOTSOCK:
		return net.ErrClosed
	default:
		return err
	}
}
