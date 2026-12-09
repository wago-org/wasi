package wasi

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wago"
	"github.com/wago-org/wasi/internal/core"
	"github.com/wago-org/wasi/p1"
	"github.com/wago-org/wasi/p2"
	"github.com/wago-org/wasi/p3"
)

// Option configures WASI execution for Run, NewCommand, NewComponent,
// NewHTTPHandler, and WithInstance.
//
// Everything is denied or isolated by default: stdin is EOF, stdout and stderr
// are discarded, the environment is empty, no host directories are mounted, and
// networking (DNS, sockets, HTTP) is disabled.
type Option func(*runConfig)

type runConfig struct {
	stdin          io.Reader
	stdout, stderr io.Writer
	args           []string
	env            []string
	mounts         []Preopen
	initialCWD     string
	wallClock      func() time.Time
	timezone       *time.Location
	random         io.Reader
	socketOpeners  []p1.SocketOpener
	socketHandles  []p1.SocketHandleOpener
	p1Limits       Preview1Limits
	limits         Limits
	lookupIP       func(context.Context, string) ([]netip.Addr, error)
	socketPolicy   SocketPolicy
	httpTransport  http.RoundTripper
	httpNext       http.RoundTripper

	maxInstances   uint32
	maxMemoryBytes uint64
	runtimeOpts    []wago.RuntimeOption
	componentOpts  []component.Option
	service        component.Service

	err error
}

func resolveConfig(defaults, overrides []Option) (runConfig, error) {
	var cfg runConfig
	for _, opt := range defaults {
		if opt != nil {
			opt(&cfg)
		}
	}
	for _, opt := range overrides {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.err != nil {
		return cfg, cfg.err
	}
	for i, arg := range cfg.args {
		if strings.IndexByte(arg, 0) >= 0 {
			return cfg, fmt.Errorf("wasi: argument %d contains a NUL byte", i)
		}
	}
	for i, entry := range cfg.env {
		if strings.IndexByte(entry, 0) >= 0 {
			return cfg, fmt.Errorf("wasi: environment entry %d contains a NUL byte", i)
		}
		key, _, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			return cfg, fmt.Errorf("wasi: environment entry %d must be KEY=VALUE", i)
		}
	}
	return cfg, nil
}

func (c *runConfig) setErr(err error) {
	if c.err == nil {
		c.err = err
	}
}

func (c *runConfig) componentRuntimeOptions(extra ...wago.RuntimeOption) []component.RuntimeOption {
	var opts []component.RuntimeOption
	if c.maxInstances != 0 {
		opts = append(opts, component.WithMaxInstances(c.maxInstances))
	}
	if c.maxMemoryBytes != 0 {
		opts = append(opts, component.WithMaxMemory(c.maxMemoryBytes))
	}
	if len(extra) > 0 || len(c.runtimeOpts) > 0 {
		wagoOpts := make([]wago.RuntimeOption, 0, len(extra)+len(c.runtimeOpts))
		wagoOpts = append(wagoOpts, extra...)
		wagoOpts = append(wagoOpts, c.runtimeOpts...)
		opts = append(opts, component.WithWagoOptions(wagoOpts...))
	}
	return opts
}

func (c *runConfig) preview1() p1.Config {
	var clocks ClockSource
	if c.wallClock != nil {
		clocks = core.NewSystemClock(c.wallClock)
	}
	return p1.Config{
		Stdin: c.stdin, Stdout: c.stdout, Stderr: c.stderr,
		Args: c.args, Env: c.env, Mounts: c.mounts,
		Sockets: c.socketOpeners, SocketHandles: c.socketHandles,
		Clocks: clocks, Rand: c.random,
		MaxOpenFiles:            c.p1Limits.MaxOpenFiles,
		MaxIOVecs:               c.p1Limits.MaxIOVecs,
		MaxSubscriptionsPerPoll: c.p1Limits.MaxSubscriptionsPerPoll,
	}
}

func (c *runConfig) componentMounts() []p2.Preopen {
	if len(c.mounts) == 0 {
		return nil
	}
	mounts := make([]p2.Preopen, len(c.mounts))
	for i, m := range c.mounts {
		mounts[i] = p2.Preopen(m)
	}
	return mounts
}

func (c *runConfig) preview2() p2.Config {
	return p2.Config{
		Stdin: p2.NewInputStream(c.stdin), Stdout: p2.NewOutputStream(c.stdout), Stderr: p2.NewOutputStream(c.stderr),
		Args: c.args, Env: c.env, Mounts: c.componentMounts(), Limits: c.limits,
		WallClock: c.wallClock, Random: c.random,
		InitialCWD: c.initialCWD, LookupIP: c.lookupIP, SocketPolicy: c.socketPolicy,
		HTTPTransport: c.httpTransport, Timezone: c.timezone,
	}
}

func (c *runConfig) preview3() p3.Config {
	return p3.Config{
		Stdin: c.stdin, Stdout: c.stdout, Stderr: c.stderr,
		Args: c.args, Env: c.env, Mounts: c.componentMounts(), Limits: c.limits,
		WallClock: c.wallClock, Random: c.random,
		InitialCWD: c.initialCWD, LookupIP: c.lookupIP, SocketPolicy: c.socketPolicy,
		HTTPTransport: c.httpTransport, Timezone: c.timezone,
		HTTPNext: c.httpNext,
	}
}

// --- Stdio ---

// WithStdin connects guest standard input to r. A nil reader produces immediate EOF.
func WithStdin(r io.Reader) Option {
	return func(c *runConfig) { c.stdin = r }
}

// WithStdout connects guest standard output to w. A nil writer discards output.
func WithStdout(w io.Writer) Option {
	return func(c *runConfig) { c.stdout = w }
}

// WithStderr connects guest standard error to w. A nil writer discards output.
func WithStderr(w io.Writer) Option {
	return func(c *runConfig) { c.stderr = w }
}

// WithInheritStdio attaches the host process's os.Stdin, os.Stdout, and os.Stderr.
func WithInheritStdio() Option {
	return func(c *runConfig) {
		c.stdin = os.Stdin
		c.stdout = os.Stdout
		c.stderr = os.Stderr
	}
}

// --- Arguments & Environment ---

// WithArgs sets the guest argument vector (including argv[0]).
func WithArgs(args ...string) Option {
	copied := append([]string(nil), args...)
	return func(c *runConfig) { c.args = copied }
}

// WithEnv adds one explicit environment variable to the guest. The host process
// environment is never inherited automatically.
func WithEnv(key, value string) Option {
	return func(c *runConfig) {
		if key == "" || strings.ContainsRune(key, '=') || strings.IndexByte(key, 0) >= 0 {
			c.setErr(fmt.Errorf("wasi: invalid environment variable key %q", key))
			return
		}
		if strings.IndexByte(value, 0) >= 0 {
			c.setErr(fmt.Errorf("wasi: environment variable %q value contains a NUL byte", key))
			return
		}
		c.env = append(c.env, key+"="+value)
	}
}

// WithEnvMap adds all key/value pairs from env in deterministic key order.
func WithEnvMap(env map[string]string) Option {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	entries := make([]struct{ k, v string }, len(keys))
	for i, k := range keys {
		entries[i] = struct{ k, v string }{k: k, v: env[k]}
	}
	return func(c *runConfig) {
		for _, e := range entries {
			WithEnv(e.k, e.v)(c)
		}
	}
}

// --- Filesystem ---

// WithReadOnlyDir mounts hostDir at guestPath with read-only permissions.
// Relative hostDir paths are resolved to absolute paths before mounting.
func WithReadOnlyDir(hostDir, guestPath string) Option {
	return mountDir(hostDir, guestPath, true, false, false)
}

// WithReadWriteDir mounts hostDir at guestPath with full read, write, and
// directory mutation permissions. Relative hostDir paths are resolved to
// absolute paths before mounting.
func WithReadWriteDir(hostDir, guestPath string) Option {
	return mountDir(hostDir, guestPath, true, true, true)
}

func mountDir(hostDir, guestPath string, read, write, mutate bool) Option {
	return func(c *runConfig) {
		if hostDir == "" {
			c.setErr(fmt.Errorf("wasi: empty host directory for mount %q", guestPath))
			return
		}
		abs, err := filepath.Abs(hostDir)
		if err != nil {
			c.setErr(fmt.Errorf("wasi: resolve host directory %q: %w", hostDir, err))
			return
		}
		c.mounts = append(c.mounts, Preopen{
			GuestPath:       guestPath,
			HostPath:        abs,
			Read:            read,
			Write:           write,
			MutateDirectory: mutate,
		})
	}
}

// WithMount adds an explicit rights-bearing directory preopen.
func WithMount(preopen Preopen) Option {
	return func(c *runConfig) { c.mounts = append(c.mounts, preopen) }
}

// WithInitialCWD sets the optional initial working directory reported to
// Preview 2 and Preview 3 components.
func WithInitialCWD(path string) Option {
	return func(c *runConfig) { c.initialCWD = path }
}

// --- Clocks & Random ---

// WithWallClock overrides the guest's realtime clock. Nil uses time.Now.
func WithWallClock(now func() time.Time) Option {
	return func(c *runConfig) { c.wallClock = now }
}

// WithTimezone sets the optional location presented through wasi:clocks/timezone.
func WithTimezone(loc *time.Location) Option {
	return func(c *runConfig) { c.timezone = loc }
}

// WithRandom overrides the guest's randomness source. Nil uses crypto/rand.Reader.
func WithRandom(r io.Reader) Option {
	return func(c *runConfig) { c.random = r }
}

// --- Networking & HTTP ---

// WithDNS enables guest name resolution via lookup. Nil denies all DNS lookups.
func WithDNS(lookup func(context.Context, string) ([]netip.Addr, error)) Option {
	return func(c *runConfig) { c.lookupIP = lookup }
}

// WithSocketPolicy selectively grants TCP and UDP socket operations.
// Nil denies all guest socket creation.
func WithSocketPolicy(policy SocketPolicy) Option {
	return func(c *runConfig) { c.socketPolicy = policy }
}

// WithAllowTCP returns a SocketPolicy option that permits TCP connections only
// to the listed endpoints.
func WithAllowTCP(endpoints ...netip.AddrPort) Option {
	allowed := append([]netip.AddrPort(nil), endpoints...)
	return WithSocketPolicy(func(_ context.Context, op SocketOperation, addr netip.AddrPort) bool {
		if op != TCPConnect {
			return false
		}
		for _, ep := range allowed {
			if addr == ep {
				return true
			}
		}
		return false
	})
}

// WithHTTPClient enables outbound HTTP requests for Preview 2 and Preview 3
// components through transport. Nil denies outbound HTTP.
func WithHTTPClient(transport http.RoundTripper) Option {
	return func(c *runConfig) { c.httpTransport = transport }
}

// WithHTTPNext sets the upstream wasi:http/handler target for Preview 3
// middleware. Nil denies forwarding.
func WithHTTPNext(next http.RoundTripper) Option {
	return func(c *runConfig) { c.httpNext = next }
}

// WithSockets supplies preopened Preview 1 socket descriptors.
func WithSockets(openers ...p1.SocketOpener) Option {
	copied := append([]p1.SocketOpener(nil), openers...)
	return func(c *runConfig) { c.socketOpeners = append(c.socketOpeners, copied...) }
}

// WithSocketHandles supplies preopened Preview 1 native socket handles.
func WithSocketHandles(openers ...p1.SocketHandleOpener) Option {
	copied := append([]p1.SocketHandleOpener(nil), openers...)
	return func(c *runConfig) { c.socketHandles = append(c.socketHandles, copied...) }
}

// --- Host Imports, Limits & Runtime Interop ---

// WithImports attaches a component.Imports bundle of custom host functions,
// resources, values, or core modules, mirroring wago.WithImports and
// component.WithImports.
func WithImports(imports *component.Imports) Option {
	if imports == nil {
		return nil
	}
	return WithComponentOptions(component.WithImports(imports))
}

// WithHostFunc registers a single Go function as a custom component host import.
// See component.WithHostFunc for supported Go function signatures.
func WithHostFunc(iface, name string, fn any) Option {
	return WithComponentOptions(component.WithHostFunc(iface, name, fn))
}

// WithComponentOptions forwards additional Component Model options (custom
// imports, resources, handle limits, etc.).
func WithComponentOptions(opts ...component.Option) Option {
	copied := append([]component.Option(nil), opts...)
	return func(c *runConfig) { c.componentOpts = append(c.componentOpts, copied...) }
}

// WithWagoOptions forwards low-level Wago runtime options (such as
// wago.WithFunctionWorkers), matching component.WithWagoOptions.
func WithWagoOptions(opts ...wago.RuntimeOption) Option {
	copied := append([]wago.RuntimeOption(nil), opts...)
	return func(c *runConfig) { c.runtimeOpts = append(c.runtimeOpts, copied...) }
}

// WithMaxInstances caps live core instances for components created by this call,
// matching component.WithMaxInstances.
func WithMaxInstances(n uint32) Option {
	return func(c *runConfig) { c.maxInstances = n }
}

// WithMaxMemory caps aggregate declared maximum linear memory in bytes for
// components created by this call, matching component.WithMaxMemory.
func WithMaxMemory(bytes uint64) Option {
	return func(c *runConfig) { c.maxMemoryBytes = bytes }
}

// WithLimits bounds host resources owned by each Preview 2 or Preview 3 instance.
func WithLimits(limits Limits) Option {
	return func(c *runConfig) { c.limits = limits }
}

// WithPreview1Limits bounds host resources owned by each Preview 1 instance.
func WithPreview1Limits(limits Preview1Limits) Option {
	return func(c *runConfig) { c.p1Limits = limits }
}

// WithRuntime reuses an existing *component.Runtime (or any component.Service)
// instead of creating a private runtime.
func WithRuntime(rt component.Service) Option {
	return func(c *runConfig) { c.service = rt }
}
