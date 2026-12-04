package wasi

import (
	"context"
	"errors"
	"sync"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wago"
	"github.com/wago-org/wasi/p1"
)

// Command reuses one WASI command's runtime and compiled code. Each run
// creates a new guest instance using the supplied configuration. Call Close
// outside streams and host callbacks.
type Command struct {
	mu        sync.Mutex
	active    sync.WaitGroup
	closeOnce sync.Once
	closeErr  error

	core   *wago.Runtime
	module *wago.Module

	component *Component
	export    commandExport
}

// NewCommand prepares a WASI command for repeated use. Preview 1 compiles
// here. Preview 2 and Preview 3 compile on the first run and cache the code.
// The caller can reuse or modify wasm after this call returns.
func NewCommand(ctx context.Context, wasm []byte, opts ...wago.RuntimeOption) (*Command, error) {
	if ctx == nil {
		return nil, errors.New("wasi: nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if isPreview1Module(wasm) {
		core := wago.NewRuntime(opts...)
		mod, err := core.Compile(wasm)
		if err != nil {
			return nil, errors.Join(err, core.Close())
		}
		if !mod.HasFunctionExport("_start") {
			return nil, errors.Join(errors.New("wasi: Preview 1 command does not export _start"), mod.Close(), core.Close())
		}
		return &Command{core: core, module: mod}, nil
	}
	export, err := findCommandExport(wasm)
	if err != nil {
		return nil, err
	}
	prepared, err := NewComponent(ctx, wasm, export.runtimeOptions(opts)...)
	if err != nil {
		return nil, err
	}
	return &Command{component: prepared, export: export}, nil
}

// Run starts a fresh instance. Component options can supply custom host
// imports for Preview 2 and Preview 3. When running concurrently, pass
// independent or concurrency-safe streams and host callbacks.
func (c *Command) Run(ctx context.Context, cfg CommandConfig, opts ...component.Option) error {
	if c.component != nil {
		err := c.component.withPrepared(ctx, func(s preparedService) error {
			return c.export.run(ctx, s, nil, cfg, opts...)
		})
		if err == errComponentClosed {
			return errors.New("wasi: command is closed")
		}
		return err
	}
	if ctx == nil {
		return errors.New("wasi: nil context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	if c.core == nil {
		c.mu.Unlock()
		return errors.New("wasi: command is closed")
	}
	if len(opts) != 0 {
		c.mu.Unlock()
		return errors.New("wasi: component options require a Preview 2 or Preview 3 command")
	}
	core, module := c.core, c.module
	c.active.Add(1)
	c.mu.Unlock()
	defer c.active.Done()
	return p1.RunCompiled(ctx, core, module, cfg.preview1())
}

// Close prevents new runs, waits for active runs, and releases the runtime
// and compiled code.
func (c *Command) Close() error {
	if c.component != nil {
		return c.component.Close()
	}
	c.closeOnce.Do(func() {
		c.mu.Lock()
		core, module := c.core, c.module
		c.core, c.module = nil, nil
		c.mu.Unlock()
		if core != nil {
			c.active.Wait()
			c.closeErr = errors.Join(module.Close(), core.Close())
		}
	})
	return c.closeErr
}
