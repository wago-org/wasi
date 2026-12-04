package socketnet

import (
	"context"
	"errors"
	"net"
	"os"
	"runtime"
	"syscall"
	"testing"
)

func TestAcceptTCPRetriesConnectionErrors(t *testing.T) {
	transient := []syscall.Errno{syscall.ECONNABORTED}
	if runtime.GOOS == "linux" {
		transient = append(transient, syscall.ENETDOWN, syscall.EPROTO, syscall.EHOSTUNREACH)
	}
	want := new(TCPConn)
	calls := 0
	got, err := acceptTCPRetrying(context.Background(), func() (*TCPConn, error) {
		calls++
		if calls > len(transient) {
			return want, nil
		}
		return nil, &net.OpError{Op: "accept", Err: &os.SyscallError{Syscall: "accept", Err: transient[calls-1]}}
	})
	if err != nil || got != want || calls != len(transient)+1 {
		t.Fatalf("accept yielded (%p, %v) after %d calls", got, err, calls)
	}
}

func TestAcceptTCPReturnsListenerErrors(t *testing.T) {
	want := &net.OpError{Op: "accept", Err: net.ErrClosed}
	calls := 0
	got, err := acceptTCPRetrying(context.Background(), func() (*TCPConn, error) {
		calls++
		return nil, want
	})
	if got != nil || err != want || calls != 1 {
		t.Fatalf("accept yielded (%p, %v) after %d calls", got, err, calls)
	}
}

func TestAcceptTCPStopsRetryingOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	got, err := acceptTCPRetrying(ctx, func() (*TCPConn, error) {
		calls++
		cancel()
		return nil, syscall.ECONNABORTED
	})
	if got != nil || !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("accept yielded (%p, %v) after %d calls", got, err, calls)
	}
}
