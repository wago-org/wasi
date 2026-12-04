// Package streamio moves bounded chunks between Go I/O and component streams.
package streamio

import (
	"context"
	"errors"
	"io"

	component "github.com/wago-org/component-model"
)

const ChunkSize = 32 << 10

type ReadFunc func(context.Context, []byte) (int, error)
type WriteFunc func(context.Context, []byte) error

type progress struct {
	result component.CopyResult
	bytes  uint32
}

// Read starts an input transfer. release runs on the I/O goroutine even if the
// guest ends early. finish runs on the scheduler after I/O and release finish.
func Read(call component.HostCall, stream *component.StreamWriter, size int, read ReadFunc, release func() error, finish func(error)) {
	pool := transferLimits(call)
	size = pool.byteChunkSize(size)
	readStream(call, pool, stream, size, uint64(size), read, stream.WriteBytes, release, nil, finish)
}

// ReadInterruptible transfers from a reader whose release function can run
// concurrently with Read and unblock it. The release function must be
// idempotent because cancellation and normal completion can overlap.
func ReadInterruptible(call component.HostCall, stream *component.StreamWriter, size int, read func([]byte) (int, error), release func() error, finish func(error)) {
	pool := transferLimits(call)
	size = pool.byteChunkSize(size)
	readStream(call, pool, stream, size, uint64(size), func(_ context.Context, buf []byte) (int, error) {
		return read(buf)
	}, stream.WriteBytes, release, func() { _ = release() }, finish)
}

// ReadValues is Read for streams carrying WIT values such as directory entries.
func ReadValues(call component.HostCall, stream *component.StreamWriter, size int, bytes uint64, read func(context.Context, []component.Value) (int, error), release func() error, finish func(error)) {
	readStream(call, transferLimits(call), stream, size, bytes, read, stream.Write, release, nil, finish)
}

func readStream[T any](call component.HostCall, pool *limits, stream *component.StreamWriter, size int, bytes uint64, read func(context.Context, []T) (int, error), send func([]T, func(component.CopyResult, uint32)), release func() error, interrupt func(), finish func(error)) {
	if !pool.claim(bytes) {
		stream.Close()
		finish(releaseWithError(release, errStreamLimit))
		return
	}
	closed := stream.Done()
	go func() {
		err := releaseWithError(release, readIntoGuest(call, closed, make([]T, size), read, send, interrupt))
		pool.release(bytes)
		_ = call.Post(func() error {
			stream.Cancel()
			stream.Close()
			finish(err)
			return nil
		})
	}()
}

func readIntoGuest[T any](call component.HostCall, closed <-chan struct{}, buf []T, read func(context.Context, []T) (int, error), send func([]T, func(component.CopyResult, uint32)), interrupt func()) error {
	ctx, cancel := context.WithCancel(call)
	defer cancel()
	if interrupt != nil {
		stop := context.AfterFunc(ctx, interrupt)
		defer stop()
	}
	go func() {
		select {
		case <-ctx.Done():
		case <-closed:
			cancel()
		}
	}()

	ack := make(chan progress, 1)
	emptyReads := 0
	for ctx.Err() == nil {
		n, err := read(ctx, buf)
		if n < 0 || n > len(buf) {
			return errors.New("invalid element count from reader")
		}
		if n == 0 && err == nil {
			emptyReads++
			if emptyReads == 100 {
				return io.ErrNoProgress
			}
		} else {
			emptyReads = 0
		}
		for data := buf[:n]; len(data) != 0; {
			chunk := data
			if err := call.Post(func() error {
				send(chunk, func(r component.CopyResult, n uint32) { ack <- progress{r, n} })
				return nil
			}); err != nil {
				return err
			}
			select {
			case p := <-ack:
				data = data[p.bytes:]
				if p.result == component.CopyDropped {
					return nil
				}
			case <-ctx.Done():
				return nil
			}
		}
		if errors.Is(err, io.EOF) || ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Write starts an output transfer with the same release and finish ordering as
// Read. finish receives the first write or release failure.
func Write(call component.HostCall, stream *component.StreamReader, size int, write WriteFunc, release func() error, finish func(error)) {
	pool := transferLimits(call)
	size = pool.byteChunkSize(size)
	if !pool.claim(uint64(size)) {
		stream.Close()
		finish(releaseWithError(release, errStreamLimit))
		return
	}
	go func() {
		err := releaseWithError(release, writeBytes(call, stream, make([]byte, size), write))
		pool.release(uint64(size))
		_ = call.Post(func() error {
			stream.Close()
			finish(err)
			return nil
		})
	}()
}

func releaseWithError(release func() error, err error) error {
	if release == nil {
		return err
	}
	return errors.Join(err, release())
}

func writeBytes(call component.HostCall, stream *component.StreamReader, buf []byte, write WriteFunc) error {
	ack := make(chan progress, 1)
	for call.Err() == nil {
		if err := call.Post(func() error {
			stream.ReadBytes(buf, func(r component.CopyResult, n uint32) { ack <- progress{r, n} })
			return nil
		}); err != nil {
			return err
		}
		var p progress
		select {
		case p = <-ack:
		case <-call.Done():
			return call.Err()
		}
		if p.bytes != 0 {
			if err := write(call, buf[:p.bytes]); err != nil {
				return err
			}
		}
		if p.result == component.CopyDropped {
			return nil
		}
	}
	return call.Err()
}

// WriteAll adapts an io.Writer to WriteFunc and detects partial writes.
func WriteAll(writer io.Writer, data []byte) error {
	n, err := writer.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}
