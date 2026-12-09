package p3

import (
	"context"
	"fmt"
	"math"
	"sync/atomic"
	"time"

	component "github.com/wago-org/component-model"
)

const (
	systemClockInterface    = "wasi:clocks/system-clock"
	monotonicClockInterface = "wasi:clocks/monotonic-clock"
	timezoneInterface       = "wasi:clocks/timezone"
)

func systemClockOptions(wall func() time.Time) []component.Option {
	if wall == nil {
		wall = time.Now
	}
	wallNow := func(context.Context, []component.Value) ([]component.Value, error) {
		now := wall()
		return []component.Value{[]component.Value{now.Unix(), uint32(now.Nanosecond())}}, nil
	}
	t := component.NewTypeTable()
	return []component.Option{
		importFunc(t, systemClockInterface+version, "now", nil, clockInstant(t), wallNow),
		importFunc(t, systemClockInterface+version, "get-resolution", nil, component.Prim("u64"), constant(uint64(1))),
	}
}

func monotonicClockOptions(maxTimers uint32) []component.Option {
	if maxTimers == 0 {
		maxTimers = 1024
	}
	var activeTimers atomic.Int64
	limit := int64(maxTimers)
	base := time.Now()
	mono := func() uint64 { return uint64(time.Since(base)) }
	monoNow := func(context.Context, []component.Value) ([]component.Value, error) {
		return []component.Value{mono()}, nil
	}

	t := component.NewTypeTable()
	u64 := component.Prim("u64")
	waitSignature := t.AsyncFunc([]component.TypeRef{u64}, component.TypeRef{})
	until := func(target uint64) uint64 {
		now := mono()
		if target <= now {
			return 0
		}
		return target - now
	}
	return []component.Option{
		importFunc(t, monotonicClockInterface+version, "now", nil, u64, monoNow),
		importFunc(t, monotonicClockInterface+version, "get-resolution", nil, u64, constant(uint64(1))),
		clockWaitOption("wait-for", func(nanos uint64) uint64 { return nanos }, waitSignature, t.Resolver(), &activeTimers, limit),
		clockWaitOption("wait-until", until, waitSignature, t.Resolver(), &activeTimers, limit),
	}
}

func clockInstant(t *component.TypeTable) component.TypeRef {
	return t.Record("seconds", component.Prim("s64"), "nanoseconds", component.Prim("u32"))
}

func timezoneOptions(location *time.Location) []component.Option {
	const iface = timezoneInterface + version
	var identifier component.Value
	debug := "timezone unavailable"
	if location != nil {
		debug = location.String()
		if debug != "Local" && debug != "" {
			if _, err := time.LoadLocation(debug); err == nil {
				identifier = debug
			}
		}
	}
	offset := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		if location == nil {
			return []component.Value{nil}, nil
		}
		fields := args[0].([]component.Value)
		seconds, nanos := fields[0].(int64), fields[1].(uint32)
		if nanos >= uint32(time.Second) {
			return []component.Value{nil}, nil
		}
		_, delta := time.Unix(seconds, int64(nanos)).In(location).Zone()
		if delta <= -24*60*60 || delta >= 24*60*60 {
			return []component.Value{nil}, nil
		}
		return []component.Value{int64(delta) * int64(time.Second)}, nil
	}
	t := component.NewTypeTable()
	stringType := component.Prim("string")
	return []component.Option{
		importFunc(t, iface, "iana-id", nil, t.Option(stringType), constant(identifier)),
		importFunc(t, iface, "utc-offset", []component.TypeRef{clockInstant(t)}, t.Option(component.Prim("s64")), offset),
		importFunc(t, iface, "to-debug-string", nil, stringType, constant(debug)),
	}
}

func clockWaitOption(name string, duration func(uint64) uint64, signature component.FuncDesc, resolve component.Resolver, active *atomic.Int64, limit int64) component.Option {
	syncWait := func(ctx context.Context, args []component.Value) ([]component.Value, error) {
		return nil, waitForClock(ctx, duration(args[0].(uint64)))
	}
	asyncWait := func(ctx context.Context, args []component.Value, call *component.AsyncCall) error {
		nanos := duration(args[0].(uint64))
		if nanos == 0 {
			return call.Resolve(nil)
		}
		if !call.CanDefer() {
			if err := waitForClock(ctx, nanos); err != nil {
				return err
			}
			return call.Resolve(nil)
		}
		if active.Add(1) > limit {
			active.Add(-1)
			return fmt.Errorf("wasi p3: concurrent clock wait limit (%d) exceeded", limit)
		}
		ctx, cancel := context.WithCancel(ctx)
		call.OnCancel(func() {
			cancel()
			_ = call.ResolveCancelled()
		})
		go func() {
			defer active.Add(-1)
			defer cancel()
			if waitForClock(ctx, nanos) == nil {
				_ = call.Resolve(nil)
			}
		}()
		return nil
	}
	return component.WithImportModes(monotonicClockInterface+version, name, syncWait, asyncWait, signature, resolve)
}

func waitForClock(ctx context.Context, nanos uint64) error {
	for nanos != 0 {
		chunk := min(nanos, math.MaxInt64)
		timer := time.NewTimer(time.Duration(chunk))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
			nanos -= chunk
		}
	}
	return nil
}
