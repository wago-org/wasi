package p2_test

import (
	"context"
	_ "embed"
	"testing"
	"time"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/p2"
)

//go:embed testdata/timezone.wasm
var timezoneComponent []byte

func TestTimezoneOffset(t *testing.T) {
	ctx := context.Background()
	rt, err := newTestComponentRuntime(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	fixed := time.FixedZone("test", -5*3600)
	for _, test := range []struct {
		location *time.Location
		seconds  uint64
		nanos    uint32
		want     int32
	}{
		{fixed, 0, 0, -5 * 3600},
		{nil, 0, 0, 0},
		{fixed, ^uint64(0), 0, 0},
		{fixed, 0, uint32(time.Second), 0},
	} {
		err := p2.WithInstance(ctx, rt, timezoneComponent, p2.Config{Timezone: test.location}, func(in *component.Instance) error {
			got, err := in.Call(ctx, "offset", test.seconds, test.nanos)
			if err == nil && (len(got) != 1 || got[0] != test.want) {
				t.Errorf("offset(%v, %d, %d) = %v, want %d", test.location, test.seconds, test.nanos, got, test.want)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
