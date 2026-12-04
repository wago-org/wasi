package p2

import (
	"context"
	"fmt"
	"math"
	"net/netip"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/wasiip"
)

type resolution struct {
	cancel context.CancelFunc
	done   chan struct{}

	// Published by closing done.
	addresses []netip.Addr
	failure   wasiip.Failure
	// Guarded by hostState.mu.
	next int
}

func nameLookupOptions(s *hostState, lookup func(context.Context, string) ([]netip.Addr, error)) []component.Option {
	var resolutions map[uint32]*resolution
	var next uint32
	resolve := func(ctx context.Context, args []component.Value) ([]component.Value, error) {
		if lookup == nil {
			return socketFailure(socketAccessDenied), nil
		}
		name, failure := wasiip.Parse(args[1].(string))
		if failure != wasiip.Success {
			return socketFailure(resolutionError(failure)), nil
		}
		s.mu.Lock()
		if s.networks >= s.limits.MaxNetworkHandles || next == math.MaxUint32 {
			s.mu.Unlock()
			return socketFailure(4), nil // out-of-memory
		}
		rep := next + 1
		handle, err := s.resources.TryNewOwn(resolveStreamResource, rep)
		if err != nil {
			s.mu.Unlock()
			return socketFailure(4), nil // out-of-memory
		}
		s.networks++
		next = rep
		ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		state := &resolution{cancel: cancel, done: make(chan struct{})}
		if resolutions == nil {
			resolutions = make(map[uint32]*resolution)
		}
		resolutions[rep] = state
		s.mu.Unlock()
		go func() {
			defer close(state.done)
			defer cancel()
			state.addresses, state.failure = name.Resolve(ctx, lookup)
		}()
		return socketSuccess(handle), nil
	}
	drop := func(_ context.Context, rep uint32) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if state := resolutions[rep]; state != nil {
			delete(resolutions, rep)
			state.cancel()
			s.networks--
		}
		return nil
	}
	readNext := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		state := resolutions[args[0].(uint32)]
		if state == nil {
			return socketFailure(9), nil // invalid-state
		}
		select {
		case <-state.done:
			if state.failure != wasiip.Success {
				return socketFailure(resolutionError(state.failure)), nil
			}
			var nextAddress component.Value
			if state.next < len(state.addresses) {
				nextAddress = wasiip.AddressValue(state.addresses[state.next])
				state.next++
			}
			return []component.Value{component.ResultValue{Payload: nextAddress}}, nil
		default:
			return socketFailure(8), nil // would-block
		}
	}
	subscribe := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		s.mu.Lock()
		state := resolutions[args[0].(uint32)]
		s.mu.Unlock()
		if state == nil {
			return nil, fmt.Errorf("wasi p2: invalid name resolution stream")
		}
		pollable, err := s.addPollable(pollableValue{
			ready: func() bool {
				select {
				case <-state.done:
					return true
				default:
					return false
				}
			},
			wait: func(ctx context.Context) error {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-state.done:
					return nil
				}
			},
		})
		if err != nil {
			return nil, err
		}
		return []component.Value{pollable}, nil
	}
	return []component.Option{
		component.WithResourceTag(ifaceIPNameLookup, "resolve-address-stream", resolveStreamResource),
		component.WithHostResourceDtor(resolveStreamResource, drop),
		custom(ifaceIPNameLookup, "resolve-addresses", resolve, resolveAddressesDesc),
		custom(ifaceIPNameLookup, "[method]resolve-address-stream.resolve-next-address", readNext, resolveNextDesc),
		custom(ifaceIPNameLookup, "[method]resolve-address-stream.subscribe", subscribe, sockSubscribe(resolveStreamResource)),
	}
}

func socketFailure(code uint32) []component.Value {
	return []component.Value{component.ResultValue{IsErr: true, Payload: code}}
}

func resolutionError(failure wasiip.Failure) uint32 {
	switch failure {
	case wasiip.AccessDenied:
		return socketAccessDenied
	case wasiip.InvalidArgument:
		return 3
	case wasiip.Unresolvable:
		return 18
	case wasiip.TemporaryFailure:
		return 19
	default:
		return 20
	}
}
