//go:build darwin || linux

package socketnet

import (
	"syscall"

	"golang.org/x/sys/unix"
)

type socketAddress = unix.Sockaddr

const (
	socketFamily4       = unix.AF_INET
	socketFamily6       = unix.AF_INET6
	socketStream        = unix.SOCK_STREAM
	socketDatagram      = unix.SOCK_DGRAM
	socketProtocolTCP   = unix.IPPROTO_TCP
	socketProtocol4     = unix.IPPROTO_IP
	socketProtocol6     = unix.IPPROTO_IPV6
	socketTTL           = unix.IP_TTL
	socketUnicastHops   = unix.IPV6_UNICAST_HOPS
	socketIPv6Only      = unix.IPV6_V6ONLY
	socketLevel         = unix.SOL_SOCKET
	socketError         = unix.SO_ERROR
	socketPollRead      = unix.POLLIN
	socketPollWrite     = unix.POLLOUT
	socketReceiveBuffer = unix.SO_RCVBUF
	socketSendBuffer    = unix.SO_SNDBUF
	socketShutRead      = unix.SHUT_RD
	socketShutWrite     = unix.SHUT_WR
	socketMaxBacklog    = unix.SOMAXCONN
)

func configureTCPBindSocket(fd int) error {
	return socketSetOption(fd, unix.SOL_SOCKET, unix.SO_REUSEADDR, 1)
}

func socketConnectError(code int) error { return syscall.Errno(code) }

func configureConnectedSocket(int) error { return nil }
