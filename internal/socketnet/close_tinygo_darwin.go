//go:build darwin && tinygo

package socketnet

import "github.com/wago-org/wasi/internal/tinygodarwin"

func closeSocket(fd int) error { return tinygodarwin.Close(fd) }
