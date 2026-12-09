package wasi_test

import (
	"context"
	_ "embed"
	"fmt"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wago"
	"github.com/wago-org/wasi"
)

//go:embed testdata/report-clock.wasm
var reportClock []byte

func ExampleNewComponent() {
	ctx := context.Background()
	wagoRT := wago.NewRuntime()
	defer wagoRT.Close()
	rt, err := component.NewRuntime(ctx, wagoRT)
	if err != nil {
		panic(err)
	}
	guest, err := wasi.NewComponent(ctx, rt, reportClock,
		wasi.WithHostFunc("app", "report-resolution", func(resolution uint64) {
			fmt.Printf("monotonic clock resolution: %d ns\n", resolution)
		}),
	)
	if err != nil {
		panic(err)
	}
	defer guest.Close()

	resolution, err := component.Call[uint64](ctx, guest, "report-clock")
	if err != nil {
		panic(err)
	}
	fmt.Printf("returned resolution: %d ns\n", resolution)
	// Output:
	// monotonic clock resolution: 1 ns
	// returned resolution: 1 ns
}
