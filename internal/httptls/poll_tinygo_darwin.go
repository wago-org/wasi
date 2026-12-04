//go:build tinygo && darwin

package httptls

// #cgo LDFLAGS: -L. -lwago-wasi-curl
import "C"

import (
	"github.com/wago-org/wasi/internal/tinygodarwin"
	"golang.org/x/sys/unix"
)

func pollSocket(fd int, write bool, timeout int) error {
	events := int16(unix.POLLIN)
	if write {
		events = unix.POLLOUT
	}
	_, err := tinygodarwin.Poll(fd, events, timeout)
	return err
}
