//go:build darwin || linux

package socketnet

import "golang.org/x/sys/unix"

func (l *TCPListener) SetBacklog(backlog uint64) error {
	return l.controlFD(func(fd int) error {
		err := socketListen(fd, int(min(backlog, 1<<31-1)))
		if err == unix.EINVAL {
			return unix.ENOTSUP
		}
		return err
	})
}

const tcpKeepCountMax = 127

func tcpOptionKey(option TCPOption, ipv6 bool) (level, name int) {
	switch option {
	case KeepAlive:
		return unix.SOL_SOCKET, unix.SO_KEEPALIVE
	case KeepAliveIdle:
		return unix.IPPROTO_TCP, tcpKeepIdle
	case KeepAliveInterval:
		return unix.IPPROTO_TCP, unix.TCP_KEEPINTVL
	case KeepAliveCount:
		return unix.IPPROTO_TCP, unix.TCP_KEEPCNT
	case HopLimit:
		if ipv6 {
			return unix.IPPROTO_IPV6, unix.IPV6_UNICAST_HOPS
		}
		return unix.IPPROTO_IP, unix.IP_TTL
	case ReceiveBuffer:
		return unix.SOL_SOCKET, unix.SO_RCVBUF
	case SendBuffer:
		return unix.SOL_SOCKET, unix.SO_SNDBUF
	default:
		return 0, 0
	}
}
