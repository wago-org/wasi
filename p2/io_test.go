package p2

import (
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"testing"
	"time"

	component "github.com/wago-org/component-model"
)

type blockingReader struct{ release <-chan struct{} }

func (r blockingReader) Read([]byte) (int, error) { <-r.release; return 0, errors.New("released") }

func TestOwnedStreamRollsBackOnHandleAllocationFailure(t *testing.T) {
	wasm, err := os.ReadFile("testdata/http.wasm")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rt, err := newTestComponentRuntime(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	err = WithInstance(ctx, rt, wasm, Config{}, func(in *component.Instance) error {
		table := in.Resources()
		if err := table.SetLimit(1); err != nil {
			return err
		}
		existing, err := table.TryNewOwn(inputStreamResource, 999)
		if err != nil {
			return err
		}
		state := &filesystemState{resources: table, limits: Limits{MaxStreams: 1}}
		drops := 0
		stream := &fileStream{read: true, onDrop: func() { drops++ }}
		if handle, err := state.addOwnedStream(inputStreamResource, stream); handle != 0 || err == nil {
			t.Fatalf("allocating above the handle limit = %d, %v", handle, err)
		}
		if len(state.streams) != 0 || drops != 1 {
			t.Fatalf("allocation rollback left %d streams and called drop %d times", len(state.streams), drops)
		}
		file, err := os.Open("testdata/http.wasm")
		if err != nil {
			return err
		}
		defer file.Close()
		if _, err := state.addOwnedStream(inputStreamResource, &fileStream{file: file, read: true}); err == nil {
			t.Fatal("file stream unexpectedly obtained a handle")
		}
		var firstByte [1]byte
		if _, err := file.Read(firstByte[:]); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("reading after failed file stream allocation returned %v, want a closed file", err)
		}
		if _, err := table.TakeOwn(inputStreamResource, existing); err != nil {
			return err
		}
		handle, err := state.addOwnedStream(inputStreamResource, stream)
		if err != nil {
			return err
		}
		rep, err := table.TakeOwn(inputStreamResource, handle)
		if err != nil {
			return err
		}
		return state.dropStream(rep)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestOptionsDoesNotPreconsumeStdin(t *testing.T) {
	release := make(chan struct{})
	done := make(chan struct{})
	go func() { Options(Config{Stdin: NewInputStream(blockingReader{release: release})}); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Options blocked consuming stdin")
	}
	close(release)
}

func TestAsyncInputWaitHonorsCancellation(t *testing.T) {
	release := make(chan struct{})
	in := newInput(blockingReader{release: release})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := in.WaitReadable(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("WaitReadable error = %v", err)
	}
	close(release)
}

func TestInputReadyPreservesBufferedByteAcrossRepeatedChecks(t *testing.T) {
	in := &readinessErrorInput{withByte: true}
	s := &hostState{stdin: in}
	for i := 0; i < 64; i++ {
		if !inputReady(s) {
			t.Fatalf("readiness check %d reported no buffered byte", i)
		}
	}
	if in.calls != 1 {
		t.Fatalf("64 readiness checks made %d host reads, want 1", in.calls)
	}
	buf := make([]byte, 1)
	if n, err := s.readStdin(buf); n != 1 || err != nil || buf[0] != 'x' {
		t.Fatalf("buffered read = %q, %d, %v", buf, n, err)
	}
}

func TestSpliceReadinessUsesCachedStdinResult(t *testing.T) {
	for _, tc := range []struct {
		name     string
		withByte bool
		err      error
	}{
		{name: "byte", withByte: true},
		{name: "error", err: io.ErrClosedPipe},
		{name: "closed", err: io.EOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := &readinessErrorInput{withByte: tc.withByte, err: tc.err}
			s := &hostState{stdin: in}
			if !inputReady(s) {
				t.Fatal("input was not ready")
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			values, err := s.waitStdinReadable(ctx)
			if values != nil || err != nil {
				t.Fatalf("wait with cached input = %v, %v; want no wait", values, err)
			}
			if in.calls != 1 {
				t.Fatalf("cached input made %d host reads, want 1", in.calls)
			}
			var dst [1]byte
			n, err := s.readStdin(dst[:])
			if tc.withByte {
				if n != 1 || err != nil || dst[0] != 'x' {
					t.Fatalf("cached byte = %q, %d, %v; want x", dst, n, err)
				}
			} else if n != 0 || err != tc.err {
				t.Fatalf("cached error = %d, %v; want %v", n, err, tc.err)
			}
		})
	}
}

type spliceEOFWaitInput struct{ waits int }

func (*spliceEOFWaitInput) TryRead([]byte) (int, error) { return 0, ErrWouldBlock }
func (in *spliceEOFWaitInput) WaitReadable(context.Context) error {
	in.waits++
	if in.waits == 1 {
		return io.EOF
	}
	return errors.New("wait after closed")
}

func TestSpliceReadinessCachesWaitEOF(t *testing.T) {
	in := &spliceEOFWaitInput{}
	s := &hostState{stdin: in}
	values, err := s.waitStdinReadable(context.Background())
	if err != nil || len(values) != 1 {
		t.Fatalf("first splice wait = %v, %v; want typed closed", values, err)
	}
	result, ok := values[0].(component.ResultValue)
	if !ok || !result.IsErr {
		t.Fatalf("first splice wait = %v; want typed closed", values)
	}
	variant, ok := result.Payload.(component.VariantValue)
	if !ok || variant.Disc != 1 {
		t.Fatalf("first splice wait = %v; want typed closed", values)
	}
	var dst [1]byte
	if n, err := s.readStdin(dst[:]); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("read after closed wait = %d, %v; want EOF", n, err)
	}
	values, err = s.waitStdinReadable(context.Background())
	if values != nil || err != nil || in.waits != 1 {
		t.Fatalf("repeat splice wait = %v, %v; underlying waits %d; want cached EOF", values, err, in.waits)
	}
}

func TestPollableQuota(t *testing.T) {
	s := &hostState{pollables: map[uint32]pollableValue{}, nextPollable: 1, limits: Limits{MaxPollables: 1}.normalized()}
	if _, err := s.addPollable(pollableValue{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.addPollable(pollableValue{}); err == nil {
		t.Fatal("second pollable exceeded quota")
	}
}

func TestPollReportsOutputErrorAsReadiness(t *testing.T) {
	failed := false
	ready, err := waitPollables(context.Background(), []pollableValue{{
		ready: func() bool { return failed },
		wait: func(context.Context) error {
			failed = true
			return io.ErrClosedPipe
		},
	}})
	if err != nil || len(ready) != 1 || ready[0] != uint32(0) {
		t.Fatalf("poll after output error = %v, %v; want ready index 0", ready, err)
	}
}

func TestPollPropagatesWaitErrorWithoutReadiness(t *testing.T) {
	_, err := waitPollables(context.Background(), []pollableValue{{
		ready: func() bool { return false },
		wait:  func(context.Context) error { return context.Canceled },
	}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("poll wait error = %v, want context cancellation", err)
	}
}

func TestBlockReportsOutputErrorAsReadiness(t *testing.T) {
	failed := false
	err := blockPollable(context.Background(), pollableValue{
		ready: func() bool { return failed },
		wait: func(context.Context) error {
			failed = true
			return io.ErrClosedPipe
		},
	})
	if err != nil {
		t.Fatalf("block after output error = %v, want readiness without a host error", err)
	}
}

func TestBlockPropagatesWaitErrorWithoutReadiness(t *testing.T) {
	err := blockPollable(context.Background(), pollableValue{
		ready: func() bool { return false },
		wait:  func(context.Context) error { return context.Canceled },
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("block wait error = %v, want context cancellation", err)
	}
}

func TestStreamAndErrorQuotas(t *testing.T) {
	limits := Limits{MaxStreams: 2, MaxErrors: 1}.normalized()
	fs := newFilesystem(nil, limits)
	if err := fs.reserveStandardStream(); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.addStream(&fileStream{}); err != nil {
		t.Fatal(err)
	}
	if err := fs.reserveStandardStream(); err == nil {
		t.Fatal("standard stream exceeded the shared stream quota")
	}
	if _, err := fs.addStream(&fileStream{}); err == nil {
		t.Fatal("file stream exceeded the shared stream quota")
	}
	fs.releaseStandardStream()
	if err := fs.reserveStandardStream(); err != nil {
		t.Fatalf("dropped standard stream did not free its slot: %v", err)
	}

	s := &hostState{errors: map[uint32]streamErrorValue{1: {err: io.ErrUnexpectedEOF}}, limits: limits}
	if _, err := s.addError(io.ErrClosedPipe); err == nil {
		t.Fatal("stream error exceeded its quota")
	}
}

type blockingWriter struct{ release <-chan struct{} }

func (w blockingWriter) Write(p []byte) (int, error) {
	<-w.release
	return len(p), nil
}

func TestOutputAdapterDoesNotBlockGuestOnSlowWriter(t *testing.T) {
	release := make(chan struct{})
	out := newOutput(blockingWriter{release: release})
	returned := make(chan error, 1)
	go func() { returned <- out.TryWrite([]byte("payload")) }()
	select {
	case err := <-returned:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("nonblocking write waited for the host writer")
	}
	if n, err := out.CheckWrite(); err != nil || n != 0 {
		t.Fatalf("check-write while blocked = %d, %v", n, err)
	}
	close(release)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := out.WaitWritable(ctx); err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
}

type flushAfterWriteRecorder struct {
	started chan struct{}
	release <-chan struct{}
	mu      sync.Mutex
	events  []string
}

func (w *flushAfterWriteRecorder) Write(p []byte) (int, error) {
	close(w.started)
	<-w.release
	w.mu.Lock()
	w.events = append(w.events, "write")
	w.mu.Unlock()
	return len(p), nil
}

func (w *flushAfterWriteRecorder) Flush() error {
	w.mu.Lock()
	w.events = append(w.events, "flush")
	w.mu.Unlock()
	return nil
}

func TestOutputAdapterQueuesFlushAfterInFlightWrite(t *testing.T) {
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	w := &flushAfterWriteRecorder{started: make(chan struct{}), release: release}
	out := newOutput(w)
	if err := out.TryWrite([]byte("payload")); err != nil {
		t.Fatal(err)
	}
	<-w.started
	if err := out.BeginFlush(); err != nil {
		t.Fatalf("flush while a prior write is in flight: %v", err)
	}
	close(release)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := out.WaitWritable(ctx); err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if got := w.events; len(got) != 2 || got[0] != "write" || got[1] != "flush" {
		t.Fatalf("operation order = %v, want [write flush]", got)
	}
}

func TestWritePermitConsumption(t *testing.T) {
	for _, tc := range []struct {
		name           string
		permit, length uint64
		wantError      bool
	}{
		{"success", 32, 32, false}, {"zero-length", 32, 0, false},
		{"over-permit", 16, 17, true}, {"over-limit", 64, 33, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &hostState{permits: map[uint32]uint64{stdoutRep: tc.permit}, limits: Limits{MaxAggregateBufferBytes: 32}.normalized()}
			err := s.consumeWritePermit(stdoutRep, tc.length)
			if (err != nil) != tc.wantError {
				t.Fatalf("write permit error=%v, wantError=%v", err, tc.wantError)
			}
			if err := s.consumeWritePermit(stdoutRep, 0); err == nil {
				t.Fatal("write left a reusable permit")
			}
		})
	}
	s := &hostState{permits: map[uint32]uint64{}, limits: Limits{MaxAggregateBufferBytes: 32}.normalized()}
	allocs := testing.AllocsPerRun(8, func() {
		s.permits[stdoutRep] = 32
		if err := s.consumeWritePermit(stdoutRep, 32); err != nil {
			t.Fatal(err)
		}
	})
	if allocs != 0 {
		t.Fatalf("successful permit consumption allocates %.0f times, want0", allocs)
	}
}

type zeroReadControlReader struct{}

func (zeroReadControlReader) Read([]byte) (int, error) { return 0, io.EOF }

func TestAsyncInputZeroReadState(t *testing.T) {
	for _, tc := range []struct {
		name               string
		result             *readResult
		closed, wantClosed bool
	}{
		{name: "open"}, {name: "closed", closed: true, wantClosed: true},
		{name: "pending-EOF", result: &readResult{err: io.EOF}, wantClosed: true},
		{name: "buffered-EOF", result: &readResult{b: []byte{'x'}, err: io.EOF}},
		{name: "pending-error", result: &readResult{err: io.ErrUnexpectedEOF}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &asyncInput{r: zeroReadControlReader{}, result: tc.result, closed: tc.closed}
			n, err := s.TryRead(nil)
			if n != 0 || errors.Is(err, io.EOF) != tc.wantClosed {
				t.Fatalf("zero read=%d,%v, wantClosed=%v", n, err, tc.wantClosed)
			}
			if s.waiting != nil {
				t.Fatal("zero read started asynchronous input")
			}
			if !tc.wantClosed && s.result != tc.result {
				t.Fatal("zero read consumed pending input/error")
			}
			allocs := testing.AllocsPerRun(8, func() { s.TryRead(nil) })
			if allocs != 0 {
				t.Fatalf("zero read allocates %.0f times", allocs)
			}
		})
	}
}

type byteAndEOFInput struct{ calls int }

func (s *byteAndEOFInput) TryRead(p []byte) (int, error) {
	s.calls++
	if len(p) == 0 {
		return 0, nil
	}
	p[0] = 'x'
	return 1, io.EOF
}
func (*byteAndEOFInput) WaitReadable(context.Context) error { return nil }
func TestInputReadyPreservesBufferedEOF(t *testing.T) {
	source := &byteAndEOFInput{}
	s := &hostState{stdin: source}
	if !inputReady(s) {
		t.Fatal("last byte was not ready")
	}
	if n, err := s.readStdin(nil); n != 0 || err != nil {
		t.Fatalf("buffered zero read=%d,%v", n, err)
	}
	var b [1]byte
	if n, err := s.readStdin(b[:]); n != 1 || err != nil || b[0] != 'x' {
		t.Fatalf("last-byte read=%d,%v,%q", n, err, b)
	}
	if !inputReady(s) || !errors.Is(s.stdinReadError, io.EOF) {
		t.Fatal("consumed EOF was not recorded as closed readiness")
	}
	if source.calls != 1 {
		t.Fatalf("closed source was probed %d times", source.calls)
	}
}

func TestReadStdinZeroPreservesReadinessState(t *testing.T) {
	for _, tc := range []struct {
		name     string
		buffered bool
		err      error
		closed   bool
	}{
		{"closed", false, io.EOF, true},
		{"buffered-EOF", true, io.EOF, false},
		{"deferred-error", false, io.ErrUnexpectedEOF, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := &byteAndEOFInput{}
			s := &hostState{stdin: source, stdinBuffered: tc.buffered, stdinReadError: tc.err}
			s.stdinProbe[0] = 'x'
			allocs := testing.AllocsPerRun(8, func() {
				n, err := s.readStdin(nil)
				if n != 0 || errors.Is(err, io.EOF) != tc.closed || (!tc.closed && err != nil) {
					t.Fatalf("zero read=%d,%v, wantClosed=%v", n, err, tc.closed)
				}
			})
			if allocs != 0 || source.calls != 0 || s.stdinBuffered != tc.buffered || s.stdinReadError != tc.err {
				t.Fatalf("zero read altered cached state: allocs=%g calls=%d buffered=%v error=%v", allocs, source.calls, s.stdinBuffered, s.stdinReadError)
			}
		})
	}
}
