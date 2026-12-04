//go:build darwin || linux || windows

package socketnet

import (
	"net"
	"syscall"
	"time"
)

type fdControl interface {
	controlFD(func(int) error) error
}

func (c *TCPBinding) controlFD(fn func(int) error) error {
	if c.fd == -1 {
		return net.ErrClosed
	}
	return fn(c.fd)
}

func getTCPOption(sock fdControl, option TCPOption, ipv6 bool) (uint64, error) {
	level, name := tcpOptionKey(option, ipv6)
	if name == 0 {
		return 0, syscall.EINVAL
	}
	var value int
	err := sock.controlFD(func(fd int) error {
		var err error
		value, err = socketGetOption(fd, level, name)
		return err
	})
	if err != nil {
		return 0, err
	}
	switch option {
	case KeepAlive:
		if value != 0 {
			return 1, nil
		}
		return 0, nil
	case KeepAliveIdle, KeepAliveInterval:
		return uint64(value) * uint64(time.Second), nil
	case ReceiveBuffer, SendBuffer:
		return uint64(value / tcpBufferScale), nil
	}
	return uint64(value), nil
}

func setTCPOption(sock fdControl, option TCPOption, ipv6 bool, value uint64) error {
	level, name := tcpOptionKey(option, ipv6)
	if name == 0 || (option != KeepAlive && value == 0) {
		return syscall.EINVAL
	}
	switch option {
	case KeepAliveIdle, KeepAliveInterval:
		// Round positive subsecond requests up and fit native TCP ranges.
		seconds := value / uint64(time.Second)
		if value%uint64(time.Second) != 0 {
			seconds++
		}
		value = min(seconds, 32767)
	case KeepAliveCount:
		value = min(value, tcpKeepCountMax)
	case HopLimit:
		value = min(value, 255)
	case ReceiveBuffer, SendBuffer:
		value = min(value, 16<<20)
	}
	return sock.controlFD(func(fd int) error {
		for {
			err := socketSetOption(fd, level, name, int(value))
			if err != syscall.ENOBUFS || value <= 1 || (option != ReceiveBuffer && option != SendBuffer) {
				return err
			}
			value /= 2
		}
	})
}

func (c *TCPBinding) GetTCPOption(option TCPOption, ipv6 bool) (uint64, error) {
	return getTCPOption(c, option, ipv6)
}
func (c *TCPBinding) SetTCPOption(option TCPOption, ipv6 bool, value uint64) error {
	return setTCPOption(c, option, ipv6, value)
}
func (c *TCPConn) GetTCPOption(option TCPOption, ipv6 bool) (uint64, error) {
	return getTCPOption(c, option, ipv6)
}
func (c *TCPConn) SetTCPOption(option TCPOption, ipv6 bool, value uint64) error {
	return setTCPOption(c, option, ipv6, value)
}
func (c *TCPListener) GetTCPOption(option TCPOption, ipv6 bool) (uint64, error) {
	return getTCPOption(c, option, ipv6)
}
func (c *TCPListener) SetTCPOption(option TCPOption, ipv6 bool, value uint64) error {
	return setTCPOption(c, option, ipv6, value)
}

func inheritTCPOptions(from TCPOptions, conn *TCPConn) {
	// Accept may establish new default timers on the connected socket.
	// Restore the listener's configured values.
	for _, option := range []TCPOption{KeepAlive, KeepAliveIdle, KeepAliveInterval, KeepAliveCount} {
		if value, err := from.GetTCPOption(option, false); err == nil {
			_ = conn.SetTCPOption(option, false, value)
		}
	}
}
