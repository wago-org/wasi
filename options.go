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

// Stdin connects guest standard input to r. A nil reader produces immediate EOF.
func Stdin(r io.Reader) Option {
	return func(c *runConfig) { c.stdin = r }
}

// Stdout connects guest standard output to w. A nil writer discards output.
func Stdout(w io.Writer) Option {
	return func(c *runConfig) { c.stdout = w }
}

// Stderr connects guest standard error to w. A nil writer discards output.
func Stderr(w io.Writer) Option {
	return func(c *runConfig) { c.stderr = w }
}

// InheritStdio attaches the host process's os.Stdin, os.Stdout, and os.Stderr.
func InheritStdio() Option {
	return func(c *runConfig) {
		c.stdin = os.Stdin
		c.stdout = os.Stdout
		c.stderr = os.Stderr
	}
}

// --- Arguments & Environment ---

// Args sets the guest argument vector (including argv[0]).
func Args(args ...string) Option {
	copied := append([]string(nil), args...)
	return func(c *runConfig) { c.args = copied }
}

// Env adds one explicit environment variable to the guest. The host process
// environment is never inherited automatically.
func Env(key, value string) Option {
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

// EnvMap adds all key/value pairs from env in deterministic key order.
func EnvMap(env map[string]string) Option {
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
			Env(e.k, e.v)(c)
		}
	}
}

// --- Filesystem ---

// ReadOnlyDir mounts hostDir at guestPath with read-only permissions.
// Relative hostDir paths are resolved to absolute paths before mounting.
func ReadOnlyDir(hostDir, guestPath string) Option {
	return mountDir(hostDir, guestPath, true, false, false)
}

// ReadWriteDir mounts hostDir at guestPath with full read, write, and
// directory mutation permissions. Relative hostDir paths are resolved to
// absolute paths before mounting.
func ReadWriteDir(hostDir, guestPath string) Option {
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

// Mount adds an explicit rights-bearing directory preopen.
func Mount(preopen Preopen) Option {
	return func(c *runConfig) { c.mounts = append(c.mounts, preopen) }
}

// InitialCWD sets the optional initial working directory reported to Preview 2
// and Preview 3 components.
func InitialCWD(path string) Option {
	return func(c *runConfig) { c.initialCWD = path }
}

// --- Clocks & Random ---

// WallClock overrides the guest's realtime clock. Nil uses time.Now.
func WallClock(now func() time.Time) Option {
	return func(c *runConfig) { c.wallClock = now }
}

// Timezone sets the optional location presented through wasi:clocks/timezone.
func Timezone(loc *time.Location) Option {
	return func(c *runConfig) { c.timezone = loc }
}

// Random overrides the guest's randomness source. Nil uses crypto/rand.Reader.
func Random(r io.Reader) Option {
	return func(c *runConfig) { c.random = r }
}

// --- Networking & HTTP ---

// DNS enables guest name resolution via lookup. Nil denies all DNS lookups.
func DNS(lookup func(context.Context, string) ([]netip.Addr, error)) Option {
	return func(c *runConfig) { c.lookupIP = lookup }
}

// WithSocketPolicy selectively grants TCP and UDP socket operations.
// Nil denies all guest socket creation.
func WithSocketPolicy(policy SocketPolicy) Option {
	return func(c *runConfig) { c.socketPolicy = policy }
}

// AllowTCP returns a SocketPolicy option that permits TCP connections only to
// the listed endpoints.
func AllowTCP(endpoints ...netip.AddrPort) Option {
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

// HTTPClient enables outbound HTTP requests for Preview 2 and Preview 3
// components through transport. Nil denies outbound HTTP.
func HTTPClient(transport http.RoundTripper) Option {
	return func(c *runConfig) { c.httpTransport = transport }
}

// HTTPNext sets the upstream wasi:http/handler target for Preview 3 middleware.
// Nil denies forwarding.
func HTTPNext(next http.RoundTripper) Option {
	return func(c *runConfig) { c.httpNext = next }
}

// Sockets supplies preopened Preview 1 socket descriptors.
func Sockets(openers ...p1.SocketOpener) Option {
	copied := append([]p1.SocketOpener(nil), openers...)
	return func(c *runConfig) { c.socketOpeners = append(c.socketOpeners, copied...) }
}

// SocketHandles supplies preopened Preview 1 native socket handles.
func SocketHandles(openers ...p1.SocketHandleOpener) Option {
	copied := append([]p1.SocketHandleOpener(nil), openers...)
	return func(c *runConfig) { c.socketHandles = append(c.socketHandles, copied...) }
}

// --- Host Imports, Limits & Runtime ---

// HostFunc registers a Go function as a custom component host import.
// See component.Func for supported Go function signatures.
func HostFunc(iface, name string, fn any) Option {
	return ComponentOptions(component.Func(iface, name, fn))
}

// ComponentOptions forwards additional Component Model options (custom imports,
// resources, handle limits, etc.).
func ComponentOptions(opts ...component.Option) Option {
	copied := append([]component.Option(nil), opts...)
	return func(c *runConfig) { c.componentOpts = append(c.componentOpts, copied...) }
}

// RuntimeOptions forwards low-level Wago runtime options (such as
// wago.WithFunctionWorkers).
func RuntimeOptions(opts ...wago.RuntimeOption) Option {
	copied := append([]wago.RuntimeOption(nil), opts...)
	return func(c *runConfig) { c.runtimeOpts = append(c.runtimeOpts, copied...) }
}

// MaxInstances caps live core instances for components created by this call.
func MaxInstances(n uint32) Option {
	return func(c *runConfig) { c.maxInstances = n }
}

// MaxMemory caps aggregate declared maximum linear memory in bytes for
// components created by this call.
func MaxMemory(bytes uint64) Option {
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

// WithComponentService reuses an existing Component Model service (or
// *component.Runtime) instead of creating a private runtime.
func WithComponentService(svc component.Service) Option {
	return func(c *runConfig) { c.service = svc }
}
