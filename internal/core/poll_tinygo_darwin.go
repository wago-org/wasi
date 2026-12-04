//go:build darwin && tinygo

package core

import (
	"github.com/wago-org/wasi/internal/tinygodarwin"
	"golang.org/x/sys/unix"
)

func pollDescriptors(fds []unix.PollFd, timeout int) (int, error) {
	return tinygodarwin.PollDescriptors(fds, timeout)
}
