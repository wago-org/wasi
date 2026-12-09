package wasi_test

import (
	"context"
	_ "embed"
	"testing"

	"github.com/wago-org/wasi"
)

// These fixtures retain the argument and environment assertions from
// WebAssembly/wasi-testsuite at de056c60895ff589996da758c91200cda41feebe.
// The AssemblyScript sources re-export the example allocator and use a
// trapping abort handler before adaptation to Preview 2.

//go:embed testdata/assemblyscript-args.component.wasm
var assemblyScriptArgs []byte

//go:embed testdata/assemblyscript-env.component.wasm
var assemblyScriptEnv []byte

func TestAssemblyScriptPreview2Commands(t *testing.T) {
	for _, test := range []struct {
		name string
		wasm []byte
		opts []wasi.Option
	}{
		{
			name: "arguments",
			wasm: assemblyScriptArgs,
			opts: []wasi.Option{wasi.WithArgs("command", "first", `the "second" arg`, "3")},
		},
		{
			name: "environment",
			wasm: assemblyScriptEnv,
			opts: []wasi.Option{
				wasi.WithArgs("command"),
				wasi.WithEnv("a", "text"),
				wasi.WithEnv("b", `escap " ing`),
				wasi.WithEnv("c", "new\nline"),
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			command, err := wasi.NewCommand(ctx, mustTestComponentRuntime(t, ctx), test.wasm)
			if err != nil {
				t.Fatal(err)
			}
			defer command.Close()
			for range 2 {
				if err := command.Run(ctx, test.opts...); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
