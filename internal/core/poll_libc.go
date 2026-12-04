//go:build linux || (darwin && !tinygo)

package core

import "golang.org/x/sys/unix"

func pollDescriptors(fds []unix.PollFd, timeout int) (int, error) {
	return unix.Poll(fds, timeout)
}
