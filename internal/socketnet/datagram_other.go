//go:build !darwin && !linux && !windows

package socketnet

import (
	"context"
	"net/netip"
	"syscall"
)

func (*UDPConn) SetUDPPeer(netip.AddrPort) (netip.AddrPort, error) {
	return netip.AddrPort{}, syscall.ENOSYS
}

func (*UDPConn) TryReceive([]byte) (int, netip.AddrPort, error) {
	return 0, netip.AddrPort{}, syscall.ENOSYS
}
func (*UDPConn) TrySend([]byte, netip.AddrPort) error     { return syscall.ENOSYS }
func (*UDPConn) DatagramReady(bool) bool                  { return true }
func (*UDPConn) WaitDatagram(context.Context, bool) error { return syscall.ENOSYS }
func (*UDPConn) BufferSize(bool) (int, error)             { return 0, syscall.ENOSYS }
