package wasi_test

import (
	"context"
	_ "embed"
	"fmt"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi"
)

//go:embed testdata/report-clock.wasm
var reportClock []byte

func ExampleNewComponent() {
	ctx := context.Background()
	guest, err := wasi.NewComponent(ctx, reportClock)
	if err != nil {
		panic(err)
	}
	defer guest.Close()

	report := component.WithHostProcedure("app", "report-resolution", func(_ context.Context, resolution uint64) error {
		fmt.Printf("monotonic clock resolution: %d ns\n", resolution)
		return nil
	})
	resolution, err := component.OneResult[uint64](guest.Call(ctx, wasi.CommandConfig{}, "report-clock", nil, component.WithStrictHostImports(), report))
	if err != nil {
		panic(err)
	}
	fmt.Printf("returned resolution: %d ns\n", resolution)
	// Output:
	// monotonic clock resolution: 1 ns
	// returned resolution: 1 ns
}
