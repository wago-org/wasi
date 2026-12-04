//go:build tinygo && linux && wasi_libcurl

package httptls

// #cgo LDFLAGS: -lcurl
import "C"

import "golang.org/x/sys/unix"

func pollSocket(fd int, write bool, timeout int) error {
	events := int16(unix.POLLIN)
	if write {
		events = unix.POLLOUT
	}
	descriptors := [1]unix.PollFd{{Fd: int32(fd), Events: events}}
	_, err := unix.Poll(descriptors[:], timeout)
	return err
}
