package wasi

import (
	"context"
	"errors"
	"sync"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wago"
)

var errComponentClosed = errors.New("wasi: component is closed")

// Component owns a runtime and compile cache for one component binary. Each
// WithInstance call creates a fresh instance with its own configuration.
type Component struct {
	mu        sync.Mutex
	active    sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
	runtime   *component.Runtime
	prepared  *component.Prepared
}

// NewComponent copies and decodes a component for repeated use with WASI.
// Core modules compile on the first instantiation and are reused until Close.
func NewComponent(ctx context.Context, wasm []byte, opts ...wago.RuntimeOption) (*Component, error) {
	return NewComponentWithLimits(ctx, wasm, CoreLimits{}, opts...)
}

// CoreLimits bounds live core instances and their combined declared maximum
// linear memory across all calls to one embedded component.
type CoreLimits = component.CoreLimits

// NewComponentWithLimits prepares a component with explicit core instance
// and memory limits. Zero fields use the Component Model runtime defaults.
func NewComponentWithLimits(ctx context.Context, wasm []byte, limits CoreLimits, opts ...wago.RuntimeOption) (*Component, error) {
	if ctx == nil {
		return nil, errors.New("wasi: nil context")
	}
	rt, err := component.NewRuntimeWithLimits(ctx, limits, opts...)
	if err != nil {
		return nil, err
	}
	prepared, err := rt.Prepare(ctx, wasm)
	if err != nil {
		return nil, errors.Join(err, rt.Close())
	}
	return &Component{runtime: rt, prepared: prepared}, nil
}

// Imports lists the prepared component's top-level imports in declaration
// order, including its WASI interfaces and application imports.
func (c *Component) Imports() []component.Import {
	if prepared := c.preparedComponent(); prepared != nil {
		return prepared.Imports()
	}
	return nil
}

// ImportMembers lists the members of an imported instance, including nested
// instances named with a path like "host#nested".
func (c *Component) ImportMembers(path string) []component.ImportMember {
	if prepared := c.preparedComponent(); prepared != nil {
		return prepared.ImportMembers(path)
	}
	return nil
}

// ExportNames returns the component's top-level export names in declaration
// order without instantiating it. It returns nil after Close.
func (c *Component) ExportNames() []string {
	if prepared := c.preparedComponent(); prepared != nil {
		return prepared.ExportNames()
	}
	return nil
}

// InterfaceExports returns the names and WIT identities of the component's
// top-level exported interfaces. It returns nil after Close.
func (c *Component) InterfaceExports() []component.InterfaceExport {
	if prepared := c.preparedComponent(); prepared != nil {
		return prepared.InterfaceExports()
	}
	return nil
}

func (c *Component) preparedComponent() *component.Prepared {
	c.mu.Lock()
	prepared := c.prepared
	c.mu.Unlock()
	return prepared
}

// preparedService supplies the already decoded binary to the preview runners.
type preparedService struct{ prepared *component.Prepared }

func (s preparedService) WithInstance(ctx context.Context, _ []byte, fn func(*component.Instance) error, opts ...component.Option) error {
	return s.prepared.WithInstance(ctx, fn, opts...)
}

// Call invokes one synchronous or asynchronous export in a fresh instance.
// Use "interface#member" for an interface function. Use WithInstance to make
// multiple calls on the same instance or to use returned handles before it closes.
func (c *Component) Call(ctx context.Context, cfg CommandConfig, export string, args []component.Value, opts ...component.Option) ([]component.Value, error) {
	var results []component.Value
	err := c.WithInstance(ctx, cfg, func(in *component.Instance) error {
		var err error
		results, err = in.Invoke(ctx, export, args...)
		return err
	}, opts...)
	return results, err
}

// WithInstance runs fn with a fresh instance and releases it on return. Add
// options to supply application imports. Concurrent calls should use separate
// or concurrency-safe streams and callbacks. Call Close outside fn.
func (c *Component) WithInstance(ctx context.Context, cfg CommandConfig, fn func(*component.Instance) error, opts ...component.Option) error {
	return c.withPrepared(ctx, func(s preparedService) error {
		return WithInstance(ctx, s, nil, cfg, fn, opts...)
	})
}

func (c *Component) withPrepared(ctx context.Context, run func(preparedService) error) error {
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
	s := preparedService{prepared: c.prepared}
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
	c.closeOnce.Do(func() {
		c.mu.Lock()
		rt, prepared := c.runtime, c.prepared
		c.runtime, c.prepared = nil, nil
		c.mu.Unlock()
		if rt != nil {
			c.active.Wait()
			c.closeErr = errors.Join(prepared.Close(), rt.Close())
		}
	})
	return c.closeErr
}
