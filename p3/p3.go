// Package p3 hosts WASI Preview 3 interfaces for WebAssembly components.
package p3

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/commandconfig"
	"github.com/wago-org/wasi/internal/streamio"
	"github.com/wago-org/wasi/internal/wasiiface"
	"github.com/wago-org/wasi/p2"
)

const (
	version = "@0.3.2"
)

// Config supplies host values scoped to a single component. Args includes
// argv[0]. Env contains KEY=VALUE entries. A blank InitialCWD omits the
// initial guest path. WallClock and Random default to time.Now and crypto/rand.
type Config struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Args           []string
	Env            []string
	InitialCWD     string
	WallClock      func() time.Time
	// Timezone is the optional location presented through wasi:clocks/timezone.
	Timezone *time.Location
	Random   io.Reader
	Mounts   []Preopen
	Limits   Limits
	// LookupIP enables name resolution. A nil callback denies all lookups.
	// The callback receives an ASCII DNS name and returns addresses in
	// connection preference order.
	LookupIP func(context.Context, string) ([]netip.Addr, error)
	// SocketPolicy selectively grants socket operations. A nil policy denies
	// socket creation.
	SocketPolicy SocketPolicy
	// HTTPTransport grants outbound requests through a caller-supplied transport.
	// A nil transport denies outbound HTTP.
	HTTPTransport http.RoundTripper
	// HTTPNext handles the upstream wasi:http/handler import of middleware.
	// A nil transport denies forwarding.
	HTTPNext    http.RoundTripper
	httpCapture func(*httpHost)
	compatInput p2.InputStream
}

// Preopen grants filesystem access beneath a configured directory.
type Preopen = p2.Preopen

// Limits bounds the filesystem, stream, and socket resources owned by the component.
type Limits = p2.Limits

// ExitError reports a nonzero Preview 3 command exit status.
type ExitError struct{ Code uint32 }

func (e *ExitError) Error() string {
	return fmt.Sprintf("wasi p3: command exited with status %d", e.Code)
}

// Run executes a wasi:cli/run export through a Component Model service.
// Options can add custom imports or a compile cache. Use WithInstance for
// other component worlds.
func Run(ctx context.Context, components component.Service, wasm []byte, cfg Config, opts ...component.Option) error {
	command, err := runExport(wasm)
	if err != nil {
		return fmt.Errorf("wasi p3: read command exports: %w", err)
	}
	return RunExport(ctx, components, wasm, command, cfg, opts...)
}

// RunExport runs the run member of a known Preview 3 command export.
// Use it when the exported interface name has already been inspected.
func RunExport(ctx context.Context, components component.Service, wasm []byte, command string, cfg Config, opts ...component.Option) error {
	if command == "" {
		return fmt.Errorf("wasi p3: component does not export wasi:cli/run@0.3")
	}
	return WithInstance(ctx, components, wasm, cfg, func(in *component.Instance) error {
		return invokeRunExport(ctx, in, command)
	}, opts...)
}

func invokeRunExport(ctx context.Context, in *component.Instance, command string) error {
	results, err := in.CallExport(ctx, command, "run")
	if err != nil {
		var exit *ExitError
		if errors.As(err, &exit) && exit.Code == 0 {
			return nil
		}
		var legacyExit *p2.ExitError
		if errors.As(err, &legacyExit) {
			if legacyExit.Code == 0 {
				return nil
			}
			return &ExitError{Code: legacyExit.Code}
		}
		return err
	}
	if len(results) != 1 {
		return fmt.Errorf("wasi p3: run returned %d values, want 1", len(results))
	}
	result, ok := results[0].(component.ResultValue)
	if !ok {
		return fmt.Errorf("wasi p3: run returned %T, want result", results[0])
	}
	if result.IsErr {
		return &ExitError{Code: 1}
	}
	return nil
}

func runExport(wasm []byte) (string, error) {
	exports, err := component.InterfaceExports(wasm)
	if err != nil {
		return "", err
	}
	var command string
	for _, export := range exports {
		if wasiiface.Matches(export.Interface, "wasi:cli/run@0.3") {
			if command != "" {
				return "", fmt.Errorf("wasi p3: component has multiple wasi:cli/run exports")
			}
			command = export.Name
		}
	}
	return command, nil
}

// WithInstance instantiates a component with Preview 3 interfaces and
// optional application-defined host imports.
func WithInstance(ctx context.Context, components component.Service, wasm []byte, cfg Config, fn func(*component.Instance) error, opts ...component.Option) error {
	if components == nil {
		return fmt.Errorf("wasi p3: nil component service")
	}
	stdin := p2.NewInputStream(cfg.Stdin)
	cfg.compatInput = stdin
	cfg.Stdout, cfg.Stderr = commandconfig.OutputPair(cfg.Stdout, cfg.Stderr)
	filesystem, closeMounts, err := p2.Preview3HostOptions(p2.Config{
		Stdin: stdin, Stdout: p2.NewOutputStream(cfg.Stdout), Stderr: p2.NewOutputStream(cfg.Stderr),
		Args: cfg.Args, Env: cfg.Env, InitialCWD: cfg.InitialCWD, WallClock: cfg.WallClock, Timezone: cfg.Timezone, Random: cfg.Random,
		Mounts: cfg.Mounts, Limits: cfg.Limits, LookupIP: cfg.LookupIP, SocketPolicy: cfg.SocketPolicy, HTTPTransport: cfg.HTTPTransport,
	})
	if err != nil {
		return fmt.Errorf("wasi p3: configure filesystem: %w", err)
	}
	defer closeMounts()
	host := append(hostOptions(cfg, true), filesystem...)
	return components.WithInstance(ctx, wasm, fn, append(host, opts...)...)
}

// Options installs the Preview 3 CLI, clocks, random, DNS, socket and HTTP interfaces.
// Use WithInstance if the component also needs filesystem imports.
func Options(cfg Config) []component.Option {
	return hostOptions(cfg, false)
}

func hostOptions(cfg Config, lazy bool) []component.Option {
	cfg.Args = append([]string(nil), cfg.Args...)
	cfg.Env = append([]string(nil), cfg.Env...)
	whenImported := func(prefix string, options func() []component.Option) component.Option {
		if !lazy {
			return component.WithOptionsFactory(options)
		}
		return component.WithMatchingInterfaceOptions(func(name string) bool {
			return strings.HasPrefix(name, prefix) && wasiiface.InSeries(name, "0.3")
		}, options)
	}
	cliOptions := func() []component.Option {
		if !lazy {
			cli := append(environmentOptions(cfg), terminalOptions(cfg)...)
			return append(cli, stdioOptions(cfg)...)
		}
		return []component.Option{
			component.WithMatchingInterfaceOptions(func(name string) bool {
				return (strings.HasPrefix(name, "wasi:cli/environment@") || strings.HasPrefix(name, "wasi:cli/exit@")) && wasiiface.InSeries(name, "0.3")
			}, func() []component.Option { return environmentOptions(cfg) }),
			whenImported("wasi:cli/terminal-", func() []component.Option { return terminalOptions(cfg) }),
			component.WithMatchingInterfaceOptions(func(name string) bool {
				return (strings.HasPrefix(name, "wasi:cli/stdin@") || strings.HasPrefix(name, "wasi:cli/stdout@") || strings.HasPrefix(name, "wasi:cli/stderr@")) && wasiiface.InSeries(name, "0.3")
			}, func() []component.Option { return stdioOptions(cfg) }),
		}
	}
	limit := cfg.Limits.MaxNetworkHandles
	if limit == 0 {
		limit = 256
	}
	opts := []component.Option{
		streamio.WithLimits(cfg.Limits.MaxStreams, cfg.Limits.MaxAggregateBufferBytes),
		whenImported("wasi:cli/", cliOptions),
		whenImported("wasi:clocks/", func() []component.Option {
			return []component.Option{
				whenImported(systemClockInterface+"@", func() []component.Option { return systemClockOptions(cfg.WallClock) }),
				whenImported(monotonicClockInterface+"@", func() []component.Option { return monotonicClockOptions(cfg.Limits.MaxPollables) }),
				whenImported(timezoneInterface+"@", func() []component.Option { return timezoneOptions(cfg.Timezone) }),
			}
		}),
		whenImported("wasi:random/", func() []component.Option { return randomOptions(cfg.Random) }),
		whenImported("wasi:sockets/", func() []component.Option {
			budget := &socketBudget{limit: limit}
			return []component.Option{
				whenImported("wasi:sockets/ip-name-lookup@", func() []component.Option {
					return []component.Option{lookupOption(cfg.LookupIP, budget)}
				}),
				component.WithInterfaceOptions("wasi:sockets/types@", func() []component.Option {
					return append(udpOptions(cfg.SocketPolicy, budget), tcpOptions(cfg.SocketPolicy, budget)...)
				}),
			}
		}),
	}
	if cfg.httpCapture != nil {
		return append(opts, component.WithOptionsFactory(func() []component.Option {
			host, imports := httpOptions(cfg.HTTPTransport, cfg.HTTPNext, limit)
			cfg.httpCapture(host)
			return imports
		}))
	}
	return append(opts, component.WithInterfaceOptions("wasi:http/", func() []component.Option {
		_, imports := httpOptions(cfg.HTTPTransport, cfg.HTTPNext, limit)
		return imports
	}))
}

func environmentOptions(cfg Config) []component.Option {
	t := component.NewTypeTable()
	str := component.Prim("string")
	args := make([]component.Value, len(cfg.Args))
	for i, value := range cfg.Args {
		args[i] = value
	}
	env := make([]component.Value, 0, len(cfg.Env))
	for _, entry := range cfg.Env {
		if key, value, ok := strings.Cut(entry, "="); ok {
			env = append(env, []component.Value{key, value})
		}
	}
	var cwd component.Value
	if cfg.InitialCWD != "" {
		cwd = cfg.InitialCWD
	}
	const environment = "wasi:cli/environment" + version
	const exit = "wasi:cli/exit" + version
	argList := t.List(str)
	envList := t.List(t.Tuple(str, str))
	cwdOption := t.Option(str)
	exitResult := t.Result(component.TypeRef{}, component.TypeRef{})
	return []component.Option{
		importFunc(t, environment, "get-arguments", nil, argList, constant(args)),
		importFunc(t, environment, "get-environment", nil, envList, constant(env)),
		importFunc(t, environment, "get-initial-cwd", nil, cwdOption, constant(cwd)),
		importFunc(t, exit, "exit", []component.TypeRef{exitResult}, component.TypeRef{},
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				var code uint32
				if args[0].(component.ResultValue).IsErr {
					code = 1
				}
				return nil, &ExitError{Code: code}
			}),
		importFunc(t, exit, "exit-with-code", []component.TypeRef{component.Prim("u8")}, component.TypeRef{},
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				return nil, &ExitError{Code: args[0].(uint32)}
			}),
	}
}

func constant(value component.Value) component.HostFunc {
	return func(context.Context, []component.Value) ([]component.Value, error) {
		return []component.Value{value}, nil
	}
}

func importFunc(t *component.TypeTable, iface, name string, params []component.TypeRef, result component.TypeRef, fn component.HostFunc) component.Option {
	return component.WithImportCustom(iface, name, fn, t.Func(params, result), t.Resolver())
}
