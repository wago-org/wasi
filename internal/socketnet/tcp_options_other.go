//go:build !darwin && !linux && !windows

package socketnet

import "syscall"

func (*TCPBinding) GetTCPOption(TCPOption, bool) (uint64, error)  { return 0, syscall.ENOSYS }
func (*TCPBinding) SetTCPOption(TCPOption, bool, uint64) error    { return syscall.ENOSYS }
func (*TCPConn) GetTCPOption(TCPOption, bool) (uint64, error)     { return 0, syscall.ENOSYS }
func (*TCPConn) SetTCPOption(TCPOption, bool, uint64) error       { return syscall.ENOSYS }
func (*TCPListener) GetTCPOption(TCPOption, bool) (uint64, error) { return 0, syscall.ENOSYS }
func (*TCPListener) SetTCPOption(TCPOption, bool, uint64) error   { return syscall.ENOSYS }
func (*TCPListener) SetBacklog(uint64) error                      { return syscall.ENOSYS }

func inheritTCPOptions(TCPOptions, *TCPConn) {}
