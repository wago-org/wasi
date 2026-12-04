//go:build !darwin && !linux && !windows

package socketnet

import (
	"context"
	"net/netip"
	"syscall"
)

type TCPBinding struct{}

func OpenTCP(bool) (*TCPBinding, error)       { return nil, syscall.ENOSYS }
func (*TCPBinding) Bind(netip.AddrPort) error { return syscall.ENOSYS }

func BindTCP(netip.AddrPort) (*TCPBinding, error) { return nil, syscall.ENOSYS }

func (*TCPBinding) LocalAddrPort() netip.AddrPort       { return netip.AddrPort{} }
func (*TCPBinding) Close() error                        { return syscall.ENOSYS }
func (*TCPBinding) Listen(uint64) (*TCPListener, error) { return nil, syscall.ENOSYS }
func (*TCPBinding) Connect(context.Context, netip.AddrPort) (*TCPConn, error) {
	return nil, syscall.ENOSYS
}
