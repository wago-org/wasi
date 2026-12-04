package streamio

import (
	"context"
	"io"
	"testing"
	"time"

	component "github.com/wago-org/component-model"
)

func TestInterruptibleReadWakesOnCancellation(t *testing.T) {
	for _, cancelByDrop := range []bool{true, false} {
		name := "invocation canceled"
		if cancelByDrop {
			name = "guest dropped stream"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			reader, writer := io.Pipe()
			defer reader.Close()
			defer writer.Close()
			closed, started := make(chan struct{}), make(chan struct{})
			done := make(chan error, 1)
			go func() {
				call := component.HostCall{Context: ctx}
				done <- readIntoGuest(call, closed, make([]byte, 1), func(_ context.Context, buf []byte) (int, error) {
					close(started)
					return reader.Read(buf)
				}, nil, func() { _ = reader.Close() })
			}()
			deadline := time.NewTimer(3 * time.Second)
			defer deadline.Stop()
			select {
			case <-started:
			case <-deadline.C:
				t.Fatal("read did not start")
			}
			if cancelByDrop {
				close(closed)
			} else {
				cancel()
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("canceled read returned %v", err)
				}
			case <-deadline.C:
				t.Fatal("cancellation did not wake the blocked read")
			}
		})
	}
}
