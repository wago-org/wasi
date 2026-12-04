//go:build darwin || linux || windows

package core

import (
	"context"
	"time"
)

func socketRecv(ctx context.Context, entry *fdEntry, bufs [][]byte, flags uint16) (int, uint16, error) {
	// A zero-sized stream read succeeds without waiting for data. Datagram
	// reads still consume (or peek at) the next datagram and report truncation.
	size := 0
	for _, buf := range bufs {
		size += len(buf)
	}
	if entry.socketType == filetypeSocketStream && size == 0 {
		return 0, 0, nil
	}
	var total int
	for {
		n, received, err := socketReceive(ctx, entry, bufs, flags&socketPeek != 0)
		if err != nil {
			return total, 0, err
		}
		if entry.socketType == filetypeSocketDgram {
			return n, received, nil
		}
		if flags&socketPeek != 0 {
			if n == size || n == 0 || flags&socketWaitAll == 0 || entry.flags&socketNonblock != 0 {
				return n, 0, nil
			}
			// Previously peeked bytes stay readable. Give the peer a chance
			// to send the remainder before looking at the head again.
			if socketReadHangup(entry) {
				return n, 0, nil
			}
			timer := time.NewTimer(time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return n, 0, ctx.Err()
			case <-timer.C:
			}
			continue
		}
		total += n
		if n == 0 || flags&socketWaitAll == 0 || total >= size {
			return total, 0, nil
		}
		for len(bufs) > 0 && n >= len(bufs[0]) {
			n -= len(bufs[0])
			bufs = bufs[1:]
		}
		if n > 0 {
			bufs[0] = bufs[0][n:]
		}
	}
}
