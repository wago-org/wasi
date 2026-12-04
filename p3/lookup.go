package p3

import (
	"context"
	"net/netip"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/wasiip"
)

func lookupOption(resolve func(context.Context, string) ([]netip.Addr, error), budget *socketBudget) component.Option {
	t := component.NewTypeTable()
	u8, u16 := component.Prim("u8"), component.Prim("u16")
	addr := t.Variant(
		component.VariantCaseSpec{Name: "ipv4", Type: t.Tuple(u8, u8, u8, u8)},
		component.VariantCaseSpec{Name: "ipv6", Type: t.Tuple(u16, u16, u16, u16, u16, u16, u16, u16)},
	)
	code := t.Variant(
		component.VariantCaseSpec{Name: "access-denied"},
		component.VariantCaseSpec{Name: "invalid-argument"},
		component.VariantCaseSpec{Name: "name-unresolvable"},
		component.VariantCaseSpec{Name: "temporary-resolver-failure"},
		component.VariantCaseSpec{Name: "permanent-resolver-failure"},
		component.VariantCaseSpec{Name: "other", Type: t.Option(component.Prim("string"))},
	)
	sig := t.Func([]component.TypeRef{component.Prim("string")}, t.Result(t.List(addr), code))
	sig.Async = true
	lookupReserved := func(ctx context.Context, name string) component.ResultValue {
		defer budget.release()
		return lookup(ctx, resolve, name)
	}
	lookupNow := func(ctx context.Context, name string) component.ResultValue {
		if resolve == nil {
			return lookupFailure(wasiip.AccessDenied)
		}
		if !budget.reserve() {
			return lookupFailure(wasiip.TemporaryFailure)
		}
		return lookupReserved(ctx, name)
	}
	syncLookup := func(ctx context.Context, args []component.Value) ([]component.Value, error) {
		return []component.Value{lookupNow(ctx, args[0].(string))}, nil
	}
	asyncLookup := func(ctx context.Context, args []component.Value, call *component.AsyncCall) error {
		name := args[0].(string)
		if resolve == nil || !call.CanDefer() {
			return call.Resolve([]component.Value{lookupNow(ctx, name)})
		}
		if !budget.reserve() {
			return call.Resolve([]component.Value{lookupFailure(wasiip.TemporaryFailure)})
		}
		ctx, cancel := context.WithCancel(ctx)
		call.OnCancel(func() {
			cancel()
			_ = call.ResolveCancelled()
		})
		go func() {
			defer cancel()
			result := lookupReserved(ctx, name)
			if ctx.Err() == nil {
				_ = call.Resolve([]component.Value{result})
			}
		}()
		return nil
	}
	return component.WithImportModes("wasi:sockets/ip-name-lookup"+version, "resolve-addresses", syncLookup, asyncLookup, sig, t.Resolver())
}

func lookup(ctx context.Context, resolve func(context.Context, string) ([]netip.Addr, error), name string) component.ResultValue {
	addresses, failure := wasiip.Resolve(ctx, resolve, name)
	if failure != wasiip.Success {
		return lookupFailure(failure)
	}
	values := make([]component.Value, len(addresses))
	for i, ip := range addresses {
		values[i] = wasiip.AddressValue(ip)
	}
	return component.ResultValue{Payload: values}
}

func lookupFailure(failure wasiip.Failure) component.ResultValue {
	return component.ResultValue{IsErr: true, Payload: component.VariantValue{Disc: uint32(failure - 1)}}
}
