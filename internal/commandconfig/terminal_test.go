package commandconfig

import (
	"context"
	"testing"

	component "github.com/wago-org/component-model"
)

func TestTerminalHandleAllocationRestoresCapacityOnFailure(t *testing.T) {
	ctx := context.Background()
	rt, err := newTestComponentRuntime(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	componentHeader := []byte{0, 'a', 's', 'm', 0x0d, 0, 1, 0}
	handles := &terminalHandles{limit: 1}
	const tag = 2
	err = rt.WithInstance(ctx, componentHeader, func(in *component.Instance) error {
		resources := in.Resources()
		handles.resources = resources
		if err := resources.SetLimit(1); err != nil {
			return err
		}
		filler, err := resources.TryNewOwn(42, 1)
		if err != nil {
			return err
		}
		if _, err := handles.open(tag, 2); err == nil {
			t.Fatal("terminal allocated a handle with a full component table")
		}
		if _, err := resources.DropOwned(filler); err != nil {
			return err
		}
		for range 2 {
			handle, err := handles.open(tag, 2)
			if err != nil {
				return err
			}
			if err := in.DropResource(ctx, "wasi:cli/terminal-output@0.3.2", "terminal-output", handle); err != nil {
				return err
			}
		}
		return nil
	}, component.WithHostResourceDtor(tag, handles.drop))
	if err != nil {
		t.Fatal(err)
	}
}
