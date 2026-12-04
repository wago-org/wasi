//go:build !linux && !windows

package socketnet

import "syscall"

func isRetryableAcceptErrno(syscall.Errno) bool { return false }
