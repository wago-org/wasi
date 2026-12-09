package wasi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wago"
	"github.com/wago-org/wasi/internal/wasiiface"
	"github.com/wago-org/wasi/p1"
	"github.com/wago-org/wasi/p2"
	"github.com/wago-org/wasi/p3"
)

// SocketOperation identifies the capability requested by a component.
type SocketOperation = p2.SocketOperation

// SocketPolicy grants a socket operation at an explicit address.
type SocketPolicy = p2.SocketPolicy

const (
	TCPBind    = p2.TCPBind
	TCPListen  = p2.TCPListen
	TCPAccept  = p2.TCPAccept
	TCPConnect = p2.TCPConnect
	UDPBind    = p2.UDPBind
	UDPConnect = p2.UDPConnect
	UDPSend    = p2.UDPSend
	UDPReceive = p2.UDPReceive
)

// Limits bounds the host resources owned by each Preview 2 or Preview 3 instance.
type Limits = p2.Limits

// Preview1Limits bounds one Preview 1 instance. A zero field uses the default
// for that resource.
type Preview1Limits struct {
	MaxOpenFiles            uint32
	MaxIOVecs               uint32
	MaxSubscriptionsPerPoll uint32
}

// WithInstance opens a component with access to its imported Preview 2 and
// Preview 3 WASI interfaces. The callback owns the instance until it returns.
func WithInstance(ctx context.Context, components component.Service, wasm []byte, fn func(*component.Instance) error, opts ...Option) error {
	cfg, err := resolveConfig(nil, opts)
	if err != nil {
		return err
	}
	return p3.WithInstance(ctx, components, wasm, cfg.preview3(), fn, cfg.componentOpts...)
}

// Run executes a WASI command (Preview 1, Preview 2, or Preview 3, detected
// automatically from wasm) and closes all runtime state before returning.
// For repeated runs of the same binary, use NewCommand.
func Run(ctx context.Context, wasm []byte, opts ...Option) (err error) {
	cfg, err := resolveConfig(nil, opts)
	if err != nil {
		return err
	}
	if isPreview1Module(wasm) {
		if len(cfg.componentOpts) != 0 {
			return errors.New("wasi: component options require a Preview 2 or Preview 3 binary")
		}
		return p1.Run(ctx, wasm, cfg.preview1(), cfg.runtimeOpts...)
	}

	command, err := findCommandExport(wasm)
	if err != nil {
		return err
	}
	if cfg.service != nil {
		return command.run(ctx, cfg.service, wasm, cfg)
	}

	adaptiveOpts := command.runtimeOptions(nil)
	// Preparing reuses the component's owned module bytes on Go. TinyGo
	// copies those modules during compilation and has lower RSS on the direct path.
	if runtime.Compiler != "tinygo" {
		rt, rtErr := component.NewRuntime(ctx, cfg.componentRuntimeOptions(adaptiveOpts...)...)
		if rtErr != nil {
			return rtErr
		}
		defer func() { err = errors.Join(err, rt.Close()) }()
		compiled, compErr := rt.Compile(ctx, wasm)
		if compErr != nil {
			return compErr
		}
		defer func() { err = errors.Join(err, compiled.Close()) }()
		return command.run(ctx, compiledService{compiled: compiled}, nil, cfg)
	}

	rt, err := component.NewRuntime(ctx, cfg.componentRuntimeOptions(adaptiveOpts...)...)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, rt.Close()) }()
	return command.run(ctx, rt, wasm, cfg)
}

// ExitCode reports a WASI command's status across all three previews. A nil
// error means status zero. If err wraps or joins a guest exit with another
// error, the exit status is still available and err retains the other error.
func ExitCode(err error) (code uint32, ok bool) {
	if err == nil {
		return 0, true
	}
	var preview1 *wago.ExitError
	if errors.As(err, &preview1) && preview1 != nil {
		return uint32(preview1.Code), true
	}
	var preview2 *p2.ExitError
	if errors.As(err, &preview2) && preview2 != nil {
		return preview2.Code, true
	}
	var preview3 *p3.ExitError
	if errors.As(err, &preview3) && preview3 != nil {
		return preview3.Code, true
	}
	return 0, false
}

type commandExport struct {
	name    string
	preview int
}

func (e commandExport) runtimeOptions(opts []wago.RuntimeOption) []wago.RuntimeOption {
	adaptive := e.preview == 3 || e.preview == 2 && runtime.Compiler == "tinygo"
	if !adaptive {
		return opts
	}
	return append([]wago.RuntimeOption{wago.WithFunctionWorkers(0)}, opts...)
}

func findCommandExport(wasm []byte) (commandExport, error) {
	exports, err := component.InterfaceExports(wasm)
	if err != nil {
		return commandExport{}, fmt.Errorf("wasi: read command exports: %w", err)
	}
	return selectCommandExport(exports)
}

func selectCommandExport(exports []component.InterfaceExport) (commandExport, error) {
	var preview2, preview3 string
	for _, export := range exports {
		switch {
		case wasiiface.Matches(export.Interface, "wasi:cli/run@0.3"):
			if preview3 != "" {
				return commandExport{}, errors.New("wasi p3: component has multiple wasi:cli/run exports")
			}
			preview3 = export.Name
		case wasiiface.Matches(export.Interface, "wasi:cli/run@0.2"):
			if preview2 == "" || export.Name < preview2 {
				preview2 = export.Name
			}
		}
	}
	if preview3 != "" {
		return commandExport{name: preview3, preview: 3}, nil
	}
	if preview2 != "" {
		return commandExport{name: preview2, preview: 2}, nil
	}
	return commandExport{}, errors.New("wasi: component has no WASI command export")
}

func (c commandExport) run(ctx context.Context, components component.Service, wasm []byte, cfg runConfig) error {
	if c.preview == 2 {
		return p2.RunExport(ctx, components, wasm, c.name, cfg.preview2(), cfg.componentOpts...)
	}
	return p3.RunExport(ctx, components, wasm, c.name, cfg.preview3(), cfg.componentOpts...)
}

func isPreview1Module(wasm []byte) bool {
	return bytes.HasPrefix(wasm, []byte("\x00asm\x01\x00\x00\x00"))
}
