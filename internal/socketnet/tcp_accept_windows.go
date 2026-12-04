package socketnet

import (
	"syscall"

	"golang.org/x/sys/windows"
)

func isRetryableAcceptErrno(err syscall.Errno) bool {
	return err == windows.WSAECONNRESET || err == windows.WSAECONNABORTED
}
