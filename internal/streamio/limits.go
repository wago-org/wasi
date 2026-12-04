package streamio

import (
	"errors"
	"sync"

	component "github.com/wago-org/component-model"
)

var errStreamLimit = errors.New("WASI stream transfer capacity exceeded")

type limitsKey struct{}

type limits struct {
	mu         sync.Mutex
	maxStreams uint32
	maxBytes   uint64
	streams    uint32
	bytes      uint64
}

// WithLimits shares transfer capacity among all WASI streams in an instance.
func WithLimits(streams uint32, bytes uint64) component.Option {
	if streams == 0 {
		streams = 256
	}
	if bytes == 0 {
		bytes = 16 << 20
	}
	return component.WithHostStateFactory(limitsKey{}, func() any {
		return &limits{maxStreams: streams, maxBytes: bytes}
	})
}

func (s *limits) byteChunkSize(requested int) int {
	if s == nil {
		return requested
	}
	// Small configured budgets still allow I/O by splitting transfers into
	// smaller chunks. Share that budget among the configured concurrent streams.
	return int(min(uint64(requested), max(uint64(1), s.maxBytes/uint64(s.maxStreams))))
}

func transferLimits(call component.HostCall) *limits {
	state, _ := call.Instance.HostState(limitsKey{}).(*limits)
	return state
}

func (state *limits) claim(size uint64) bool {
	if state == nil {
		return true
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.streams >= state.maxStreams || size > state.maxBytes-state.bytes {
		return false
	}
	state.streams++
	state.bytes += size
	return true
}

func (s *limits) release(size uint64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.streams--
	s.bytes -= size
	s.mu.Unlock()
}
