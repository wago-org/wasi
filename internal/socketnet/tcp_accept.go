package socketnet

import (
	"context"
	"errors"
	"syscall"
	"time"
)

// AcceptTCPRetrying skips connection-local failures on a live listener.
// The context controls retries. The caller controls blocking I/O with the
// listener's deadline or by closing it.
func (l *TCPListener) AcceptTCPRetrying(ctx context.Context) (*TCPConn, error) {
	return acceptTCPRetrying(ctx, l.AcceptTCP)
}

func acceptTCPRetrying(ctx context.Context, accept func() (*TCPConn, error)) (*TCPConn, error) {
	for ctx.Err() == nil {
		conn, err := accept()
		if err == nil {
			return conn, nil
		}
		var errno syscall.Errno
		if !errors.As(err, &errno) || errno != syscall.ECONNABORTED && !isRetryableAcceptErrno(errno) {
			return nil, err
		}
		// A persistent kernel error must not turn the accept loop into a spin.
		timer := time.NewTimer(time.Millisecond)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
		}
	}
	return nil, ctx.Err()
}
