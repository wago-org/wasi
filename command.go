package wasi

import (
	"context"
	"errors"
	"sync"

	"github.com/wago-org/wago"
	"github.com/wago-org/wasi/p1"
)

// Command reuses one WASI command's runtime and compiled code. Each Run
// creates a fresh guest instance using the default options supplied to
// NewCommand plus any per-run options. Call Close outside streams and callbacks.
type Command struct {
	mu        sync.Mutex
	active    sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
	defaults  []Option

	core   *wago.Runtime
	module *wago.Module

	component *Component
	export    commandExport
}

// NewCommand prepares a WASI command (Preview 1, 2, or 3) for repeated runs.
// Preview 1 compiles immediately; Preview 2 and Preview 3 compile on first run
// and cache the compiled code. Options supplied here serve as defaults for
// every Run call.
func NewCommand(ctx context.Context, wasm []byte, opts ...Option) (*Command, error) {
	if ctx == nil {
		return nil, errors.New("wasi: nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cfg, err := resolveConfig(opts, nil)
	if err != nil {
		return nil, err
	}
	defaults := append([]Option(nil), opts...)
	if isPreview1Module(wasm) {
		if len(cfg.componentOpts) != 0 {
			return nil, errors.New("wasi: component options require a Preview 2 or Preview 3 command")
		}
		core := wago.NewRuntime(cfg.runtimeOpts...)
		mod, err := core.Compile(wasm)
		if err != nil {
			return nil, errors.Join(err, core.Close())
		}
		if !mod.HasFunctionExport("_start") {
			return nil, errors.Join(errors.New("wasi: Preview 1 command does not export _start"), mod.Close(), core.Close())
		}
		return &Command{core: core, module: mod, defaults: defaults}, nil
	}
	export, err := findCommandExport(wasm)
	if err != nil {
		return nil, err
	}
	adaptive := export.runtimeOptions(nil)
	compOpts := make([]Option, 0, len(defaults)+1)
	if len(adaptive) > 0 {
		compOpts = append(compOpts, WithWagoOptions(adaptive...))
	}
	compOpts = append(compOpts, defaults...)
	comp, err := NewComponent(ctx, wasm, compOpts...)
	if err != nil {
		return nil, err
	}
	return &Command{component: comp, export: export, defaults: defaults}, nil
}

// Run starts a fresh guest instance. Options supplied here extend or override
// the defaults passed to NewCommand.
func (c *Command) Run(ctx context.Context, opts ...Option) error {
	if c == nil {
		return errors.New("wasi: command is closed")
	}
	cfg, err := resolveConfig(c.defaults, opts)
	if err != nil {
		return err
	}
	if c.component != nil {
		err := c.component.withCompiled(ctx, func(s compiledService) error {
			return c.export.run(ctx, s, nil, cfg)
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
	if len(cfg.componentOpts) != 0 {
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
	if c == nil {
		return nil
	}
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
