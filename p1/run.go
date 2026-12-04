package p1

import (
	"context"
	"errors"
	"fmt"

	"github.com/wago-org/wago"
)

// Run executes a Preview 1 command and releases its instance and compiled
// module. A nonzero WASI exit is returned as *wago.ExitError.
func Run(ctx context.Context, wasm []byte, cfg Config, options ...wago.RuntimeOption) (err error) {
	if ctx == nil {
		return fmt.Errorf("wasi p1: nil context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	rt := wago.NewRuntime(options...)
	defer func() { err = errors.Join(err, rt.Close()) }()
	mod, err := rt.Compile(wasm)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, mod.Close()) }()
	return RunCompiled(ctx, rt, mod, cfg)
}

// RunCompiled executes a Preview 1 command in a fresh instance of mod. The
// caller retains ownership of rt and mod and can reuse them across calls.
func RunCompiled(ctx context.Context, rt *wago.Runtime, mod *wago.Module, cfg Config) (err error) {
	if ctx == nil {
		return fmt.Errorf("wasi p1: nil context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if rt == nil || mod == nil {
		return fmt.Errorf("wasi p1: a runtime and compiled module are required")
	}
	if !mod.HasFunctionExport("_start") {
		return errors.New("wasi: Preview 1 command does not export _start")
	}
	if cfg.Context == nil {
		cfg.Context = ctx
	}
	imports, closeImports, err := NewImports(cfg)
	if err != nil {
		return err
	}
	defer closeImports()
	in, err := rt.Instantiate(ctx, mod, wago.WithImports(imports))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, in.Close()) }()
	_, err = in.InvokeContext(ctx, "_start")
	var exit *wago.ExitError
	if errors.As(err, &exit) && exit.Code == 0 {
		return nil
	}
	return err
}
