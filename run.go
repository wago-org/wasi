package wasi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"runtime"
	"time"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wago"
	"github.com/wago-org/wasi/internal/core"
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

// CommandConfig supplies Go I/O and guest values to Run. Args includes argv[0].
// Env contains explicit KEY=VALUE entries. Mounts grant filesystem access.
type CommandConfig struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Args, Env      []string
	Mounts         []Preopen
	// WallClock supplies the guest's realtime clock. Nil uses time.Now.
	WallClock func() time.Time
	// Random supplies guest randomness. Nil uses crypto/rand.Reader.
	Random io.Reader
	// SocketOpeners explicitly supply Preview 1 socket descriptors.
	SocketOpeners []p1.SocketOpener
	// SocketHandles supplies owned Preview 1 native handles after SocketOpeners.
	SocketHandles  []p1.SocketHandleOpener
	Preview1Limits Preview1Limits
	// Limits applies to Preview 2 and Preview 3.
	Limits Limits
	// InitialCWD, LookupIP, and SocketPolicy apply to component commands.
	InitialCWD   string
	LookupIP     func(context.Context, string) ([]netip.Addr, error)
	SocketPolicy SocketPolicy
	// Timezone supplies the optional component timezone interface.
	Timezone *time.Location
	// HTTPTransport enables HTTP requests for Preview 2 and Preview 3.
	HTTPTransport http.RoundTripper
	// HTTPNext handles the upstream wasi:http/handler import of Preview 3 middleware.
	HTTPNext http.RoundTripper
}

// WithInstance opens a component with access to its imported Preview 2 and
// Preview 3 interfaces. The callback owns the use of the instance until it
// returns, and options can add application-specific imports.
func WithInstance(ctx context.Context, components component.Service, wasm []byte, cfg CommandConfig, fn func(*component.Instance) error, opts ...component.Option) error {
	return p3.WithInstance(ctx, components, wasm, cfg.preview3(), fn, opts...)
}

// Run executes a WASI command, choosing its preview from the binary. It closes
// all guest instances and runtime state before returning. Use RunComponent to
// reuse a component runtime and a preview's own package for specific limits.
func Run(ctx context.Context, wasm []byte, cfg CommandConfig, opts ...wago.RuntimeOption) (err error) {
	if isPreview1Module(wasm) {
		return p1.Run(ctx, wasm, cfg.preview1(), opts...)
	}

	command, err := findCommandExport(wasm)
	if err != nil {
		return err
	}
	opts = command.runtimeOptions(opts)
	// Preparing reuses the component's owned module bytes on Go. TinyGo
	// copies those modules during compilation and has lower RSS on the direct path.
	if runtime.Compiler != "tinygo" {
		prepared, prepareErr := NewComponent(ctx, wasm, opts...)
		if prepareErr != nil {
			return prepareErr
		}
		defer func() { err = errors.Join(err, prepared.Close()) }()
		return prepared.withPrepared(ctx, func(s preparedService) error {
			return command.run(ctx, s, nil, cfg)
		})
	}

	rt, err := component.NewRuntime(ctx, opts...)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, rt.Close()) }()
	return command.run(ctx, rt, wasm, cfg)
}

// RunComponent runs a WASI 0.2 or 0.3 command using an existing component
// runtime. Supply a compile cache to reuse compiled code across calls.
func RunComponent(ctx context.Context, components component.Service, wasm []byte, cfg CommandConfig, opts ...component.Option) error {
	command, err := findCommandExport(wasm)
	if err != nil {
		return err
	}
	return command.run(ctx, components, wasm, cfg, opts...)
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

func (c commandExport) run(ctx context.Context, components component.Service, wasm []byte, cfg CommandConfig, opts ...component.Option) error {
	if c.preview == 2 {
		return p2.RunExport(ctx, components, wasm, c.name, cfg.preview2(), opts...)
	}
	return p3.RunExport(ctx, components, wasm, c.name, cfg.preview3(), opts...)
}

func isPreview1Module(wasm []byte) bool {
	return bytes.HasPrefix(wasm, []byte("\x00asm\x01\x00\x00\x00"))
}

func (cfg CommandConfig) preview1() p1.Config {
	var clocks ClockSource
	if cfg.WallClock != nil {
		clocks = core.NewSystemClock(cfg.WallClock)
	}
	return p1.Config{
		Stdin: cfg.Stdin, Stdout: cfg.Stdout, Stderr: cfg.Stderr,
		Args: cfg.Args, Env: cfg.Env, Mounts: cfg.Mounts, Sockets: cfg.SocketOpeners, SocketHandles: cfg.SocketHandles,
		Clocks: clocks, Rand: cfg.Random,
		MaxOpenFiles: cfg.Preview1Limits.MaxOpenFiles, MaxIOVecs: cfg.Preview1Limits.MaxIOVecs,
		MaxSubscriptionsPerPoll: cfg.Preview1Limits.MaxSubscriptionsPerPoll,
	}
}

func (cfg CommandConfig) componentMounts() []p2.Preopen {
	if len(cfg.Mounts) == 0 {
		return nil
	}
	mounts := make([]p2.Preopen, len(cfg.Mounts))
	for i, mount := range cfg.Mounts {
		mounts[i] = p2.Preopen(mount)
	}
	return mounts
}

func (cfg CommandConfig) preview2() p2.Config {
	return p2.Config{
		Stdin: p2.NewInputStream(cfg.Stdin), Stdout: p2.NewOutputStream(cfg.Stdout), Stderr: p2.NewOutputStream(cfg.Stderr),
		Args: cfg.Args, Env: cfg.Env, Mounts: cfg.componentMounts(), Limits: cfg.Limits,
		WallClock: cfg.WallClock, Random: cfg.Random,
		InitialCWD: cfg.InitialCWD, LookupIP: cfg.LookupIP, SocketPolicy: cfg.SocketPolicy, HTTPTransport: cfg.HTTPTransport, Timezone: cfg.Timezone,
	}
}

func (cfg CommandConfig) preview3() p3.Config {
	return p3.Config{
		Stdin: cfg.Stdin, Stdout: cfg.Stdout, Stderr: cfg.Stderr,
		Args: cfg.Args, Env: cfg.Env, Mounts: cfg.componentMounts(), Limits: cfg.Limits,
		WallClock: cfg.WallClock, Random: cfg.Random,
		InitialCWD: cfg.InitialCWD, LookupIP: cfg.LookupIP, SocketPolicy: cfg.SocketPolicy, HTTPTransport: cfg.HTTPTransport, Timezone: cfg.Timezone,
		HTTPNext: cfg.HTTPNext,
	}
}
