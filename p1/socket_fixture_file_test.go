//go:build linux || darwin

package p1_test

import (
	"os"
	"sync/atomic"
	"testing"

	"github.com/wago-org/wasi/p1"
)

func openLoopbackListener(t *testing.T) loopbackListener {
	t.Helper()
	file, addr, err := openLoopbackListenerFile()
	if err != nil {
		t.Fatal(err)
	}
	var transferred atomic.Bool
	t.Cleanup(func() {
		if !transferred.Load() {
			_ = file.Close()
		}
	})
	return loopbackListener{
		addr: addr,
		config: p1.Config{Sockets: []p1.SocketOpener{func() (*os.File, error) {
			transferred.Store(true)
			return file, nil
		}}},
		closed: func() bool { return file.Fd() == ^uintptr(0) },
	}
}
