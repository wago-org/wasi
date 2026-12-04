//go:build !darwin && !linux && !windows

package core

import (
	"context"
	"errors"
	"os"
)

var errSocketUnsupported = errors.New("wasi: host socket descriptors are unsupported on this platform")

func makeSocketEntry(*os.File) (*fdEntry, error) { return nil, errSocketUnsupported }

func openSocketHandle(SocketHandleOpener) (*fdEntry, error) { return nil, errSocketUnsupported }

func socketAccept(context.Context, *fdEntry) (*fdEntry, error) { return nil, errSocketUnsupported }

func socketRecv(context.Context, *fdEntry, [][]byte, uint16) (int, uint16, error) {
	return 0, 0, errSocketUnsupported
}

func socketSend(context.Context, *fdEntry, [][]byte) (int, error) { return 0, errSocketUnsupported }

func socketShutdown(*fdEntry, uint16) error { return errSocketUnsupported }

func socketErrno(err error) uint64 {
	if errors.Is(err, errSocketUnsupported) {
		return wasiENotsup
	}
	return errno(err)
}
