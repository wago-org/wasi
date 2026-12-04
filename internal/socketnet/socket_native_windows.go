package socketnet

import (
	"net/netip"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type socketAddress = windows.Sockaddr

const (
	socketFamily4       = windows.AF_INET
	socketFamily6       = windows.AF_INET6
	socketStream        = windows.SOCK_STREAM
	socketDatagram      = windows.SOCK_DGRAM
	socketProtocolTCP   = windows.IPPROTO_TCP
	socketProtocol4     = windows.IPPROTO_IP
	socketProtocol6     = windows.IPPROTO_IPV6
	socketTTL           = windows.IP_TTL
	socketUnicastHops   = windows.IPV6_UNICAST_HOPS
	socketIPv6Only      = windows.IPV6_V6ONLY
	socketLevel         = windows.SOL_SOCKET
	socketError         = 0x1007 // SO_ERROR
	socketExclusive     = ^windows.SO_REUSEADDR
	socketPollRead      = pollReadNormal
	socketPollWrite     = pollWriteNormal
	socketReceiveBuffer = windows.SO_RCVBUF
	socketSendBuffer    = windows.SO_SNDBUF
	socketShutRead      = 0
	socketShutWrite     = 1
	socketMaxBacklog    = windows.SOMAXCONN
	sendFlags           = 0
)

var socketAcceptProc = winsock.NewProc("accept")

var startWinsock = sync.OnceValue(func() error {
	var data windows.WSAData
	return windows.WSAStartup(0x0202, &data)
})

func socketOpen(domain, kind, protocol int) (int, error) {
	if err := startWinsock(); err != nil {
		return -1, err
	}
	fd, err := windows.Socket(domain, kind, protocol)
	return int(fd), normalizeWinsock(err)
}

func socketCloseOnExec(fd int) error {
	return windows.SetHandleInformation(windows.Handle(fd), windows.HANDLE_FLAG_INHERIT, 0)
}

func socketSetNonblock(fd int, enabled bool) error {
	var value uint32
	if enabled {
		value = 1
	}
	result, _, err := socketIoctl.Call(uintptr(fd), nonblockingSocket, uintptr(unsafe.Pointer(&value)))
	if int32(result) != 0 {
		return normalizeWinsock(err)
	}
	return nil
}

func configureTCPBindSocket(fd int) error {
	return socketSetOption(fd, socketLevel, socketExclusive, 1)
}

func configureConnectedSocket(fd int) error {
	// Preserve the connected TCP behavior of Go's Windows net package.
	return socketSetOption(fd, socketProtocolTCP, windows.TCP_NODELAY, 1)
}

func socketBind(fd int, addr socketAddress) error {
	return normalizeWinsock(windows.Bind(windows.Handle(fd), addr))
}

func socketName(fd int) (socketAddress, error) {
	addr, err := windows.Getsockname(windows.Handle(fd))
	return addr, normalizeWinsock(err)
}

func socketConnect(fd int, addr socketAddress) error {
	err := windows.Connect(windows.Handle(fd), addr)
	if err == windows.WSAEWOULDBLOCK || err == windows.WSAEINPROGRESS {
		return syscall.EINPROGRESS
	}
	return normalizeWinsock(err)
}

func socketConnectError(code int) error { return normalizeWinsock(syscall.Errno(code)) }

func socketListen(fd, backlog int) error {
	return normalizeWinsock(windows.Listen(windows.Handle(fd), backlog))
}

func socketAccept(fd int) (int, socketAddress, error) {
	var raw windows.RawSockaddrAny
	size := int32(unsafe.Sizeof(raw))
	child, _, err := socketAcceptProc.Call(uintptr(fd), uintptr(unsafe.Pointer(&raw)), uintptr(unsafe.Pointer(&size)))
	if windows.Handle(child) == windows.InvalidHandle {
		return -1, nil, normalizeWinsock(err)
	}
	remote, err := raw.Sockaddr()
	if err != nil {
		_ = windows.Closesocket(windows.Handle(child))
		return -1, nil, err
	}
	return int(child), remote, nil
}

func socketPoll(fd int, events int16, timeout int) (int16, error) {
	entry := windowsPollFD{socket: windows.Handle(fd), events: events}
	result, _, err := wsaPoll.Call(uintptr(unsafe.Pointer(&entry)), 1, uintptr(timeout))
	if int32(result) < 0 {
		return 0, normalizeWinsock(err)
	}
	return entry.result, nil
}

func socketRead(fd int, buf []byte) (int, error) {
	buffer := windows.WSABuf{Len: uint32(min(len(buf), 1<<31-1)), Buf: unsafe.SliceData(buf)}
	var n, flags uint32
	err := windows.WSARecv(windows.Handle(fd), &buffer, 1, &n, &flags, nil, nil)
	return int(n), normalizeWinsock(err)
}

func socketSend(fd int, buf []byte, flags int) (int, error) {
	buffer := windows.WSABuf{Len: uint32(min(len(buf), 1<<31-1)), Buf: unsafe.SliceData(buf)}
	var n uint32
	err := windows.WSASend(windows.Handle(fd), &buffer, 1, &n, uint32(flags), nil, nil)
	return int(n), normalizeWinsock(err)
}

func socketShutdown(fd, how int) error {
	return normalizeWinsock(windows.Shutdown(windows.Handle(fd), how))
}

func closeSocket(fd int) error  { return normalizeWinsock(windows.Closesocket(windows.Handle(fd))) }
func suppressSIGPIPE(int) error { return nil }

func toSockaddr(addr netip.AddrPort) (socketAddress, error) { return windowsSockaddr(addr) }
func fromSockaddr(addr socketAddress) netip.AddrPort        { return windowsAddrPort(addr) }
