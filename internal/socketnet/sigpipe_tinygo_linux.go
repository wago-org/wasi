//go:build tinygo && linux

package socketnet

import "golang.org/x/sys/unix"

const sendFlags = unix.MSG_NOSIGNAL

func suppressSIGPIPE(int) error { return nil }
