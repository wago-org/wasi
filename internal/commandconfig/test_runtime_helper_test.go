package commandconfig

import (
	"context"
	"testing"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wago"
)

func newTestComponentRuntime(t testing.TB, ctx context.Context, opts ...component.RuntimeOption) (*component.Runtime, error) {
	t.Helper()
	wagoRT := wago.NewRuntime()
	t.Cleanup(func() { _ = wagoRT.Close() })
	return component.NewRuntime(ctx, wagoRT, opts...)
}

func mustTestComponentRuntime(t testing.TB, ctx context.Context, opts ...component.RuntimeOption) *component.Runtime {
	t.Helper()
	rt, err := newTestComponentRuntime(t, ctx, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return rt
}
