//go:build !tinygo && (darwin || linux)

package socketnet

import "syscall"

func (c *UDPConn) controlFD(fn func(int) error) error     { return controlNetFD(c, fn) }
func (c *TCPConn) controlFD(fn func(int) error) error     { return controlNetFD(c, fn) }
func (c *TCPListener) controlFD(fn func(int) error) error { return controlNetFD(c, fn) }

func controlNetFD(c syscall.Conn, fn func(int) error) error {
	conn, err := c.SyscallConn()
	if err != nil {
		return err
	}
	var opErr error
	if err := conn.Control(func(fd uintptr) { opErr = fn(int(fd)) }); err != nil {
		return err
	}
	return opErr
}
