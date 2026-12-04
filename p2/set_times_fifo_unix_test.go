//go:build linux || darwin

package p2

import (
	"os"
	"syscall"
	"testing"
	"time"

	component "github.com/wago-org/component-model"
)

func TestSetTimesUnderPathFlagsDoesNotWaitForFIFOWriter(t *testing.T) {
	root := t.TempDir()
	if err := createTestFIFO(root+"/pipe", 0o600); err != nil {
		t.Fatal(err)
	}
	base, err := openPreopenDirectory(root, true)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2007, time.August, 9, 10, 11, 12, 0, time.UTC)
	result := make(chan error, 1)
	go func() {
		defer base.Close()
		result <- setTimesUnderPathFlags(base, "pipe", 0, component.VariantValue{Disc: 0}, timestampForTest(want), time.Now)
	}()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		// Release a read-only open blocked while waiting for a FIFO writer.
		if fd, err := syscall.Open(root+"/pipe", syscall.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = syscall.Close(fd)
		}
		t.Fatal("FIFO timestamp update blocked waiting for a writer")
	}
	info, err := os.Stat(root + "/pipe")
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 || !info.ModTime().Equal(want) {
		t.Fatalf("FIFO timestamps = %v, %v", info, err)
	}
}
