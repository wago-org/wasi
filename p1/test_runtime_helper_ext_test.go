package p1_test

import (
	"testing"

	"github.com/wago-org/wago"
)

func newTestWagoRuntime(t testing.TB) *wago.Runtime {
	t.Helper()
	rt := wago.NewRuntime()
	t.Cleanup(func() { _ = rt.Close() })
	return rt
}
