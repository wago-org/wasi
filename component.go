package wasi

import (
	"context"
	"errors"
	"sync"

	component "github.com/wago-org/component-model"
)

var errComponentClosed = errors.New("wasi: component is closed")

// Component owns a runtime and compiled code for one WASI component binary.
// Each Call or WithInstance creates a fresh guest instance with WASI imports
// and any configured host functions.
type Component struct {
	mu        sync.Mutex
	active    sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
	defaults  []Option
	runtime   *component.Runtime
	compiled  *component.Component
}

// NewComponent copies and decodes a component for repeated use with WASI.
// Core modules compile on first instantiation and are reused until Close.
// Options supplied here apply to every instance; use MaxInstances, MaxMemory,
// RuntimeOptions, HostFunc, ReadOnlyDir, etc.
func NewComponent(ctx context.Context, wasm []byte, opts ...Option) (*Component, error) {
	if ctx == nil {
		return nil, errors.New("wasi: nil context")
	}
	cfg, err := resolveConfig(opts, nil)
	if err != nil {
		return nil, err
	}
	rt, err := component.NewRuntime(ctx, cfg.componentRuntimeOptions()...)
	if err != nil {
		return nil, err
	}
	compiled, err := rt.Compile(ctx, wasm)
	if err != nil {
		return nil, errors.Join(err, rt.Close())
	}
	return &Component{
		defaults: append([]Option(nil), opts...),
		runtime:  rt,
		compiled: compiled,
	}, nil
}

// Imports lists the component's top-level imports in declaration order,
// including its WASI interfaces and application imports.
func (c *Component) Imports() []component.Import {
	if compiled := c.compiledComponent(); compiled != nil {
		return compiled.Imports()
	}
	return nil
}

// ImportMembers lists the members of an imported instance, including nested
// instances named with a path like "host#nested".
func (c *Component) ImportMembers(path string) []component.ImportMember {
	if compiled := c.compiledComponent(); compiled != nil {
		return compiled.ImportMembers(path)
	}
	return nil
}

// Exports returns the component's top-level export names in declaration order
// without instantiating it. It returns nil after Close.
func (c *Component) Exports() []string {
	if compiled := c.compiledComponent(); compiled != nil {
		return compiled.Exports()
	}
	return nil
}

// InterfaceExports returns the names and WIT identities of the component's
// top-level exported interfaces. It returns nil after Close.
func (c *Component) InterfaceExports() []component.InterfaceExport {
	if compiled := c.compiledComponent(); compiled != nil {
		return compiled.InterfaceExports()
	}
	return nil
}

func (c *Component) compiledComponent() *component.Component {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	compiled := c.compiled
	c.mu.Unlock()
	return compiled
}

// compiledService supplies the already decoded binary to the preview runners.
type compiledService struct{ compiled *component.Component }

func (s compiledService) WithInstance(ctx context.Context, _ []byte, fn func(*component.Instance) error, opts ...component.Option) error {
	return s.compiled.WithInstance(ctx, fn, opts...)
}

// Call invokes one synchronous or asynchronous export in a fresh instance.
// It implements component.Caller so component.Call[T](ctx, comp, export, args...)
// works directly. Use WithInstance for per-call options, multiple calls on one
// instance, or returned handles.
func (c *Component) Call(ctx context.Context, export string, args ...component.Value) ([]component.Value, error) {
	var results []component.Value
	err := c.WithInstance(ctx, func(in *component.Instance) error {
		var err error
		results, err = in.Call(ctx, export, args...)
		return err
	})
	return results, err
}

// WithInstance runs fn with a fresh instance and releases it on return.
// Options supplied here extend or override the defaults passed to NewComponent.
// Call Close outside fn.
func (c *Component) WithInstance(ctx context.Context, fn func(*component.Instance) error, opts ...Option) error {
	allOpts := make([]Option, 0, len(c.defaults)+len(opts))
	allOpts = append(allOpts, c.defaults...)
	allOpts = append(allOpts, opts...)
	return c.withCompiled(ctx, func(s compiledService) error {
		return WithInstance(ctx, s, nil, fn, allOpts...)
	})
}

func (c *Component) withCompiled(ctx context.Context, run func(compiledService) error) error {
	if c == nil {
		return errComponentClosed
	}
	if ctx == nil {
		return errors.New("wasi: nil context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	if c.runtime == nil {
		c.mu.Unlock()
		return errComponentClosed
	}
	s := compiledService{compiled: c.compiled}
	c.active.Add(1)
	c.mu.Unlock()
	defer c.active.Done()
	if err := ctx.Err(); err != nil {
		return err
	}
	return run(s)
}

// Close prevents new instances, waits for active callbacks, and releases the
// runtime and compiled code.
func (c *Component) Close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		c.mu.Lock()
		rt, compiled := c.runtime, c.compiled
		c.runtime, c.compiled = nil, nil
		c.mu.Unlock()
		if rt != nil {
			c.active.Wait()
			c.closeErr = errors.Join(compiled.Close(), rt.Close())
		}
	})
	return c.closeErr
}
