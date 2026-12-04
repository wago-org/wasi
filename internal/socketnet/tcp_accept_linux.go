package socketnet

import "syscall"

// Linux accept can report pending errors on the incoming connection itself.
func isRetryableAcceptErrno(err syscall.Errno) bool {
	switch err {
	case syscall.ENETDOWN, syscall.EPROTO, syscall.ENOPROTOOPT, syscall.EHOSTDOWN,
		syscall.ENONET, syscall.EHOSTUNREACH, syscall.EOPNOTSUPP, syscall.ENETUNREACH:
		return true
	default:
		return false
	}
}
