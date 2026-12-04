package socketnet

import "golang.org/x/sys/windows"

const (
	tcpBufferScale  = 1
	tcpKeepCountMax = 255
)

func (l *TCPListener) SetBacklog(backlog uint64) error {
	return l.controlFD(func(fd int) error {
		return socketListen(fd, int(min(backlog, 1<<31-1)))
	})
}

func tcpOptionKey(option TCPOption, ipv6 bool) (level, name int) {
	switch option {
	case KeepAlive:
		return windows.SOL_SOCKET, windows.SO_KEEPALIVE
	case KeepAliveIdle:
		return windows.IPPROTO_TCP, windows.TCP_KEEPIDLE
	case KeepAliveInterval:
		return windows.IPPROTO_TCP, windows.TCP_KEEPINTVL
	case KeepAliveCount:
		return windows.IPPROTO_TCP, windows.TCP_KEEPCNT
	case HopLimit:
		if ipv6 {
			return windows.IPPROTO_IPV6, windows.IPV6_UNICAST_HOPS
		}
		return windows.IPPROTO_IP, windows.IP_TTL
	case ReceiveBuffer:
		return windows.SOL_SOCKET, windows.SO_RCVBUF
	case SendBuffer:
		return windows.SOL_SOCKET, windows.SO_SNDBUF
	default:
		return 0, 0
	}
}

func socketGetOption(fd, level, name int) (int, error) {
	value, err := windows.GetsockoptInt(windows.Handle(fd), level, name)
	return value, normalizeWinsock(err)
}

func socketSetOption(fd, level, name, value int) error {
	return normalizeWinsock(windows.SetsockoptInt(windows.Handle(fd), level, name, value))
}
