<div align="center">
  <h1><code>wasi</code></h1>
  <p>WASI for Wago, with explicit host access and guest permissions.</p>
</div>

`github.com/wago-org/wasi` bundles Preview 1, Preview 2 and Preview 3.
Preview 1 hosts core WebAssembly commands. Preview 2 and Preview 3 host
command and HTTP components through Wago's Component Model plugin. Each preview
supports explicitly configured stdio, arguments, environment, and filesystem
preopens. Go embedders can grant networking capabilities per instance.

All providers expose an empty guest environment by default. Configure `env`
explicitly when a component needs selected values; the host process environment
is never inherited implicitly.

The plugin has no import-time side effects. Generated Wago runtimes call
`register.Providers()` and activate only the exact providers recorded in
`wago-lock.json`.

## Install

```sh
wago add wago-org/wasi
```

For a package root, `wago add` offers to install everything or lets you choose
individual providers. Explicit provider paths skip that choice:

```sh
wago add wago-org/wasi/p1
wago add wago-org/wasi/p2
wago add wago-org/wasi/p3
```

Non-interactive root installs select everything. Authority grants and contract
bindings remain explicit in the reviewed lock graph.

### 0.3 breaking changes

Version 0.3 deliberately removes the compatibility surface instead of carrying
ambiguous security defaults forward:

- `github.com/wago-org/wasi/unstable` has been removed. Use `/p1` and the
  standard `wasi_snapshot_preview1` module.
- `Config.Preopens` and the `preopens` JSON field have been removed. Use
  rights-bearing `Mounts` entries.
- P1 `Config.Now` has been removed. Supply a `ClockSource` when overriding
  clocks.
- P2 `Args` is the complete argument vector, including `argv[0]`; `ProgramName`
  is gone.
- P2 stream configuration accepts only `InputStream` and `OutputStream`. Adapt
  ordinary Go I/O with `NewInputStream` and `NewOutputStream`.

Configure a bounded preopen and keep stdout/stderr attached to the process:

```sh
wago plugin config github.com/wago-org/wasi/p1 \
  '{"mounts":[{"guest":"/data","host":"/srv/guest-data","read":true}],"maxOpenFiles":256}'
```

Then run a command module. The module path becomes `argv[0]`; trailing values are
the remaining guest arguments.

```sh
wago run command.wasm first second
```

## Snapshots

| Plugin ID | Wasm import module | Status |
| --- | --- | --- |
| `github.com/wago-org/wasi` | All providers below | Experimental bundle |
| `github.com/wago-org/wasi/p1` | `wasi_snapshot_preview1` | Experimental (Beta target) |
| `github.com/wago-org/wasi/p2` | WASI 0.2 `wasi:cli/command` imports | Experimental |
| `github.com/wago-org/wasi/p3` | WASI 0.3 `wasi:cli/command` imports | In development |

The root selects all three provider paths. Selecting `/p2` or `/p3` also selects
`github.com/wago-org/component-model`; the reviewed
lock graph binds the component runtime contract to the WASI command provider.
Run a selected command component with `wago run command.wasm arg1 arg2`.
Core-only Preview 1 users do not load the component runtime.

## Write a command by hand

Save this as `command.wat`. The core function returns the discriminant for
`result::ok`. The Component Model lift adapts it to the Preview 3 run interface.

```wat
(component
  (core module $body
    (func (export "run") (result i32) (i32.const 0)))
  (core instance $core (instantiate $body))
  (func $run async (result (result))
    (canon lift (core func $core "run")))
  (instance $command (export "run" (func $run)))
  (export "wasi:cli/run@0.3.2" (instance $command)))
```

```sh
wasm-tools parse command.wat -o command.wasm
wago run command.wasm
```

The [Preview 3 stdio fixture](p3/testdata/stdio.wat) connects a guest stream
to stdin and stdout.

Use `implements` to give a WASI interface a local name. The
[aliased clock command](testdata/aliased-clocks-command.wat) imports two
instances of the same clock interface. Pass
`component.WithDeclaredImport("custom-clock", "get-resolution", fn)` to
`cmd.Run` to bind the named instance while the other uses the WASI clock.

### Open a file through a read-only mount

The [read-only preopen example](examples/read-only-preopen/command.wat)
looks up its directory with `wasi:filesystem/preopens.get-directories`,
opens `message.txt` for reading, then verifies that a write-only open is
denied. Its [Go host](examples/read-only-preopen/main.go) mounts one directory
at `/data` and sets only the `Read` right.

```sh
mkdir -p preopen-demo/data
printf 'Hello from the host\n' > preopen-demo/data/message.txt
wasm-tools parse examples/read-only-preopen/command.wat -o preopen-demo/command.wasm
go run ./examples/read-only-preopen preopen-demo/command.wasm preopen-demo/data
```

The guest opens `message.txt` relative to its directory descriptor. The host
accepts a relative directory argument and resolves it to an absolute path
before passing it to `wasi.Run`.

### Adapt an AssemblyScript Preview 1 command

Wago can run a Preview 1 core module directly. To package an AssemblyScript
command as a Preview 2 component, copy
[preview2-command-allocator.ts](examples/assemblyscript/preview2-command-allocator.ts)
next to `command.ts` and re-export the function from `command.ts`.

```ts
export { cabi_realloc } from "./preview2-command-allocator";
```

The adapter uses this export for fresh allocations for its stack and state,
so AssemblyScript's heap reserves both. If the command already provides a
Canonical ABI allocator, use that allocator.

Compile the guest, pass the Preview 1 command adapter to `wasm-tools`, and
run the resulting component.

```sh
asc command.ts --exportStart _start -o command.wasm
wasm-tools component new command.wasm \
  --adapt wasi_snapshot_preview1=wasi_snapshot_preview1.command.wasm \
  -o command.component.wasm
wago run command.component.wasm
```

## Run from Go

Run a command with ordinary Go I/O and explicit guest arguments. The binary
selects its WASI preview.

```go
err := wasi.Run(ctx, wasm, wasi.CommandConfig{
    Args:   []string{"command.wasm", "first"},
    Stdout: os.Stdout,
    Stderr: os.Stderr,
})
```

Use `wasi.ExitCode(err)` to read the guest's status across all three previews.
It reports `(0, true)` for a successful run and `ok == false` when a run
fails without a guest exit status.

For repeated launches, use `wasi.NewCommand`. It owns the runtime and reuses
compiled code across runs. Each `Run` creates a fresh guest instance with its
own arguments, environment, streams, and preopens.

```go
cmd, err := wasi.NewCommand(ctx, wasm)
if err != nil {
    return err
}
defer cmd.Close()

err = cmd.Run(ctx, wasi.CommandConfig{
    Args: []string{"command.wasm", "first"},
    Env: []string{"MODE=production"},
    Stdout: os.Stdout,
    Mounts: []wasi.Preopen{{GuestPath: "/data", HostPath: "/srv/data", Read: true}},
})
```

`Run` and `NewCommand` use adaptive compilation for Preview 3 commands.
They also use it for Preview 2 commands on TinyGo.
Larger core modules can use up to four workers, including on ARM64 TinyGo
with `-scheduler=threads`. Pass `wago.WithFunctionWorkers(1)` for serial
compilation or a larger value to set a worker limit. Pass
`wago.WithFunctionWorkers(0)` to opt into adaptive compilation for other
previews or when using `NewComponent`.

Set `CommandConfig.Preview1Limits` for core commands and `CommandConfig.Limits`
for components. Set `WallClock` or `Random` to supply your own realtime clock
or randomness in any preview. If you already have a Component Model runtime, use
`wasi.RunComponent` with your compile cache.

For other component worlds, `wasi.NewComponent` owns the runtime and compile
cache. It supplies the WASI interfaces the binary imports. Each call lets you
configure a fresh guest and optionally register application imports. The
[hand-written clock component](testdata/report-clock.wat) calls a WASI clock
and passes its resolution to a Go callback. Build it with
`wasm-tools parse testdata/report-clock.wat -o report-clock.wasm` and read the
binary into `wasm`.

```go
guest, err := wasi.NewComponent(ctx, wasm)
if err != nil {
    return err
}
defer guest.Close()

report := component.WithHostProcedure("app", "report-resolution", func(_ context.Context, resolution uint64) error {
    fmt.Printf("monotonic clock resolution: %d ns\n", resolution)
    return nil
})
resolution, err := component.OneResult[uint64](guest.Call(ctx, wasi.CommandConfig{}, "report-clock", nil, component.WithStrictHostImports(), report))
if err != nil {
    return err
}
fmt.Printf("returned resolution: %d ns\n", resolution)
```

Pass `"interface#function"` to `Call` for an interface member. Use
`guest.Imports()` to check which WASI interfaces and application imports
the binary declares. `guest.ImportMembers("app")` lists the members of
the application import, including `report-resolution` in this example.
Use `guest.ExportNames()` to list top-level exports or
`guest.InterfaceExports()` to see exported interfaces and their WIT identities
before instantiation.
Use `guest.WithInstance` for several calls on the same guest or to work with
returned resources, streams, or futures before the instance closes. If you
already share a runtime, pass it to `wasi.WithInstance`.
Inside the callback, `in.FunctionExports()` lists the exact names you can
pass to `in.Invoke`.

The typed import helpers also accept callbacks with zero or two parameters.
For example, use `component.WithHostFunction0` for a getter or
`component.WithHostProcedure2` for a callback that takes two arguments and
returns an error.

Preview 3 application imports declared as `async func` can use the same typed
Go callbacks. The callback must honor its context's cancellation and may run
concurrently. `guest.Call` waits for the export to finish. To manage a pending
call explicitly, use `in.CallAsync` inside `WithInstance`.

Use `wasi.NewComponentWithLimits(ctx, wasm, wasi.CoreLimits{Instances: 8,
MemoryBytes: 256 << 20})` to cap the aggregate number and declared maximum
linear memory of live core instances across concurrent calls. These limits
apply independently of the per-instance WASI resources in `CommandConfig.Limits`.

Run the [Go example](example_test.go) with `go test -run '^ExampleNewComponent$' .`.
It binds the callback using the signature declared in the component.

## Preview 1 Go API

Use `p1.Run(ctx, wasm, p1.Config{…})` for Preview 1 settings such as the clock
source or descriptor limits. A command can also receive an existing socket
on Linux, macOS, and Windows. Each opener transfers an owned socket file to
the instance. With no filesystem mounts, the first socket is guest descriptor 3.

```go
err := p1.Run(ctx, wasm, p1.Config{
    Sockets: []p1.SocketOpener{listener.File},
})
```

Here `listener` is a Go `*net.TCPListener`. For manual instantiation,
`p1.NewImports(config)` returns the imports and a cleanup function. Call it
when the instance closes.

If the host already owns a Winsock `SOCKET` or a Unix socket descriptor,
use `p1.Config.SocketHandles`. Each opener transfers its handle on success.
Use `wasi.CommandConfig.SocketHandles` with the preview-selecting API.
On TinyGo for Windows, use `SocketHandles` because `net.TCPListener.File`
is unavailable.

## Preview 2 Go API

The Preview 2 provider publishes a typed command service. Embedders can also
run against an already leased Component Model service directly:

```go
err := p2.Run(ctx, components, componentBytes, p2.Config{
    Stdin:  p2.NewInputStream(strings.NewReader("input\n")),
    Stdout: p2.NewOutputStream(os.Stdout),
    Stderr: p2.NewOutputStream(os.Stderr),
    Args:   []string{"command.wasm", "first", "second"},
    Env:    []string{"MODE=production"},
    Mounts: []p2.Preopen{{
        GuestPath: "/data", HostPath: "/srv/my-component-data",
        Read: true, Write: true, MutateDirectory: true,
    }},
})
```

The runner finds the component's versioned `wasi:cli/run` export, executes it,
and closes the complete adapter graph before returning. A command error is
reported as `*p2.ExitError`. Filesystem access is limited to configured
preopens. Descriptor-relative traversal rejects absolute paths and keeps parent
steps and symlink targets inside the preopen.

Set `Read: true` for a read-only mount. Set `Write: true` and
`MutateDirectory: true` as well when the guest needs to create, edit, or remove
files. A handwritten guest that reopens a directory with `open-at` must request
the `mutate-directory` flag on the new descriptor to make changes through it.
Use the `write` flag when opening a file for writing. The directory descriptor
authorizes that open through `mutate-directory` and the mount's write grant.
Use the original preopen directly if you only need to operate relative to the
mount root. The [directory rights fixture](p2/testdata/directory-rights.wat)
shows both kinds of reopen.

On Linux, macOS, and Windows, Preview 2 and 3 `link-at` accept
`symlink-follow` and confine both lookups to their directory descriptors.
With no preopens, the guest sees no host filesystem. Set
`Config.LookupIP` to provide a resolver. Set `Config.SocketPolicy` to grant
the guest individual TCP or UDP operations by address. Socket creation is
denied when the policy is nil.

## Preview 3 Go API

`p3.Run` executes a WASI 0.3 command. Use `p3.WithInstance` for handwritten
components with custom exports and imports. For example, call a component's
top-level async export named `process`:

```go
components, err := component.NewRuntime(ctx)
if err != nil {
    return err
}
defer components.Close()

return p3.WithInstance(ctx, components, wasm, p3.Config{Stdout: os.Stdout},
    func(instance *component.Instance) error {
        _, err := instance.Invoke(ctx, "process")
        return err
    })
```

Preview 3 filesystem operations use the same rights-aware host paths as
Preview 2. Set `Config.LookupIP` to provide name resolution for an instance.
Use `Config.SocketPolicy` to grant TCP or UDP operations. This example
allows the component to connect to one local service.

```go
endpoint := netip.MustParseAddrPort("127.0.0.1:8080")
config := p3.Config{
    SocketPolicy: func(_ context.Context, op p3.SocketOperation, addr netip.AddrPort) bool {
        return op == p3.TCPConnect && addr == endpoint
    },
}
```

Preview 3 TCP accepts arrive on a stream of owned sockets. The accept stream
can outlive the original listener handle.

Preview 1 socket preopens and Preview 2 and 3 TCP and datagram operations
have Linux, macOS, and Windows backends.

## HTTP components

Use `wasi.PrepareHTTPHandler` to serve a Preview 2 or Preview 3 component
with Go's `net/http`. It owns the runtime, selects the preview from the
component's exports, and creates a fresh instance for each request. Requests
reuse the decoded binary and compiled code.

```go
handler, err := wasi.PrepareHTTPHandler(ctx, wasm, wasi.CommandConfig{
    HTTPTransport: transport,
})
if err != nil {
    return err
}
mux.Handle("/api/", handler)
```

Call `handler.Close()` when the server shuts down. If you already share a
Component Model runtime, pass it to `wasi.NewHTTPHandler` and close the
handler before closing the runtime.

`wasi.ListenTCP` returns a `net.Listener` for `http.Server.Serve`. It uses
Wago's TCP backend on Go and TinyGo. The
[HTTP server example](examples/http-server/main.go) combines the listener and
the component handler. To serve the
[handwritten Preview 3 handler](p3/testdata/http_server.wat) on loopback, run
these commands and then request `http://127.0.0.1:8080/` from another terminal.

```sh
wasm-tools parse p3/testdata/http_server.wat -o handler.wasm
go run ./examples/http-server handler.wasm
```

For a TinyGo host, build the same example and run the resulting binary.

```sh
tinygo build -scheduler=threads -gc=conservative -o http-server ./examples/http-server
./http-server handler.wasm
```

Use `wasi.PrepareHTTPHandlerWithLimits` for a handler with a custom
`wasi.CoreLimits` budget. It caps live core instances and their combined
declared maximum linear memory across requests. Use `CommandConfig.Limits`
for per-request WASI resource limits.

A nil `HTTPTransport` denies outbound HTTP. A configured `http.RoundTripper`
controls which destinations a component can reach. Use
`wasi.NewHTTPTransport(policy, lookup)` for pooled HTTP and HTTPS connections.
The policy checks each new connection's resolved address. On TinyGo, HTTPS
uses system libcurl on macOS. Linux builds can enable HTTPS with
`-libc=glibc -tags=wasi_libcurl` and a linkable system libcurl.
For other TinyGo builds, supply an HTTPS-capable `RoundTripper`.
Use `wasi.NewHTTPTransportWithConfig` with `RootCAFile` to configure a PEM CA
bundle for private HTTPS endpoints.
The same configuration field is available
on `p2.Config`, `p3.Config`, and `wasi.CommandConfig`. Components can set
connection, first response body byte, and between-body-bytes timeouts.

For Preview 3 middleware, set `CommandConfig.HTTPNext` to the
`http.RoundTripper` that receives forwarded requests through the imported
`wasi:http/handler` interface. It is a separate capability from
`HTTPTransport`, which serves the guest's `wasi:http/client` import.

## TinyGo hosts

The WASI integration tests run on Linux and macOS with TinyGo 0.45.0. Use
the threads scheduler and conservative GC for cancellable contexts. The same
Go embedding APIs are available for both compilers.

```sh
tinygo build -scheduler=threads -gc=conservative .
```

For repeated command runs, use `wasi.NewCommand` to reuse compiled code while
giving each run a fresh instance. TinyGo's `-opt=2` reduced first-run and
warm-run times on the Preview 3 command suite on macOS, with a larger host
binary and higher peak RSS than the default `-opt=z` build.

The Windows test target uses an experimental TinyGo build with native thread
scheduling and `-gc=precise`. The selected Preview 3 suites pass under Wine 11
with a local correction to Wine's UDP disconnect handling. Native Windows
qualification is pending.

## Host authorities

The Preview 1 providers request four required, non-inheriting Wago authorities:

| Authority | Scope | Why |
| --- | --- | --- |
| `host.import.define` | exactly `wasi_snapshot_preview1` | Define Preview 1 host functions |
| `host.caller.identify` | identity only | Keep descriptor tables separate without instance control |
| `host.arguments.read` | this runtime's immutable argv | Implement `args_*` without process-global state |
| `instance.close.observe` | opaque close events | Close the departed guest's files |

There is no runtime, module, invocation, compiler, or managed-instance authority.
Narrowing the import-module grant to an empty or different scope fails closed.

Preview 2 and Preview 3 request only `host.arguments.read`. Configure filesystem
preopens in each provider's reviewed configuration.

The root is a policy-free bundle provider: it requests no authority and depends
on all three providers. P1 is a leaf. P2 and P3 depend on the Component
Model plugin and bind its typed component service. Wago validates the complete
dependency and contract graph before registration.

## Guest capabilities

Host authorities govern what the Go plugin may do to Wago. Guest capabilities
govern which imported functions a WebAssembly module may exercise. WASI labels
every import with one of these narrower capabilities:

| Capability | Surface |
| --- | --- |
| `wasi.fd.read` | Stream and descriptor reads |
| `wasi.fd.write` | Stream and descriptor writes |
| `wasi.fd.manage` | Descriptor close, seek, stat, rights, and renumbering |
| `wasi.path.read` | Path metadata and symlink reads below preopens |
| `wasi.path.open` | Open paths with descriptor rights bounded by the configured mount |
| `wasi.path.write` | Path creation and mutation below preopens |
| `wasi.arguments.read` | Guest argv |
| `wasi.environment.read` | Guest environment |
| `wasi.clock.read` | Clock resolution and time |
| `wasi.random.read` | Cryptographic randomness |
| `wasi.process.exit` | `proc_exit` |
| `wasi.poll` | `poll_oneoff` |
| `wasi.scheduler.yield` | `sched_yield` |
| `wasi.socket` | Explicitly supplied host sockets |
| `wasi.unsupported` | Signal compatibility stub |

For programmatic instantiation, allow only what the module needs:

```go
instance, err := runtime.Instantiate(ctx, module, wago.WithPolicy(wago.Policy{
    AllowedCapabilities: []wago.Capability{
        wasi.CapFDWrite,
        wasi.CapArgumentsRead,
        wasi.CapProcessExit,
    },
}))
```

Preview 1 multiplexes stdout and files through the same descriptor syscalls, so
`wasi.fd.read` and `wasi.fd.write` intentionally describe descriptor operations,
not a misleading per-resource distinction. Filesystem reach is independently
bounded by the configured preopens and WASI descriptor rights.

## Configuration

Plugin configuration is strict JSON. Unknown fields, `null`, relative host paths,
unclean guest paths, malformed environment entries, trailing JSON, and limits
outside the documented ranges are rejected before the provider factory runs.

| Field | Values | Default |
| --- | --- | --- |
| `stdin` | `"inherit"` or `"eof"` | `"inherit"` |
| `stdout`, `stderr` | `"inherit"` or `"discard"` | `"inherit"` |
| `env` | Up to 4096 explicit `KEY=VALUE` strings | Empty |
| `mounts` | Up to 64 `{guest,host,read,write,mutateDirectory}` rights-aware preopens | None |
| `maxOpenFiles` | 3 to 65536, including stdio and preopens | 1024 |
| `maxIOVecs` | 1 to 65536 Preview 1 iovecs per call | 1024 |
| `maxSubscriptionsPerPoll` | 1 to 65536 Preview 1 subscriptions per call | 1024 |

Preview 2 and Preview 3 share the same nested `limits` object.

| Limits | Default |
| --- | --- |
| `maxDescriptors`, `maxStreams`, `maxErrors`, `maxNetworkHandles` | 256 each |
| `maxDirectoryStreams` | 64 |
| `maxPollables`, `maxPollInputs` | 1024 each |
| `maxDirectoryEntryBytes` | 1 MiB |
| `maxAggregateBufferBytes` | 16 MiB |

Preview 1 opens configured preopens during plugin startup. A missing directory
or exhausted descriptor bound fails startup and rolls back the plugin load.
Preview 2 and Preview 3 open preopens for each component instance. Closing the
instance releases its descriptors.

## Go API

The explicit provider is ordinary data:

```go
provider := p1.Provider()
digest, err := wago.DefinitionDigest(provider.Definition)
if err != nil {
    return err
}

grants := make([]wago.AuthorityGrant, len(provider.Definition.Authorities))
for i, request := range provider.Definition.Authorities {
    grants[i] = wago.AuthorityGrant{Name: request.Name, Scope: request.Scope}
}

runtime := wago.NewRuntime(wago.WithGuestArguments([]string{"command.wasm", "first"}))
defer runtime.Close()
err = runtime.LoadPlugins(ctx, wago.PluginSet{
    Providers: []wago.PluginProvider{provider},
    Selections: []wago.PluginSelection{{
        ID: provider.Definition.ID,
        DefinitionDigest: digest,
        Grants: grants,
    }},
})
```

Embedders that deliberately bypass plugin review can keep using the raw import
bundle:

```go
imports := wasi.Imports(wasi.Config{Stdout: os.Stdout, Args: []string{"command.wasm"}})
instance, err := wago.Instantiate(compiled, wago.InstantiateOptions{Imports: imports})
```

The root `wasi.Imports` API remains a low-level Preview 1 convenience. The same
API is available directly from `p1`.

## Syscall coverage

Implemented groups include stdio, args/environment, clocks, random, descriptor
I/O and metadata, preopens, path operations, polling, scheduling, and process
exit. Preview 1 socket calls require explicitly supplied host sockets.
The legacy `proc_raise` import returns `ENOTSUP`, matching Wasmtime's Preview 1 behavior.

Every guest pointer is bounds checked. Preopen path traversal is confined below
the opened directory using Linux `openat2` resolution rules, a Darwin
descriptor walk that opens every component with `O_NOFOLLOW`, or Windows
root-relative NT handles. Linux, macOS, and Windows can follow the source
of a `path_link` request within the preopen.

## Compatibility and testing

Preview 1 supports `linux/amd64`, `linux/arm64`, `darwin/amd64`,
`darwin/arm64`, `windows/amd64`, and `windows/arm64`. The component runtime
supports the same list except `darwin/amd64`. Socket capabilities depend on
the platform as described above.

For development across repositories, use a Go workspace with the WASI,
Component Model, and Wago checkouts at matching revisions.

```sh
go test ./...
go test -race ./...
go vet ./...
```

The checked-in integration fixtures are built from `p1/testdata/rust-smoke`
and the Rust crates under `p2/testdata` with Rust's `wasm32-wasip1` and
`wasm32-wasip2` targets. They exercise real Rust stdio, filesystem, socket
denial, stdin, arguments, environment, random
seeding, clocks, and polling on Wago rather than synthetic WAT alone.

The hermetic suite covers the host boundary, descriptor rights and lifecycle,
path confinement, malformed memory, polling, strict plugin configuration, exact
authority grants, bundle dependencies, and the explicit catalog. The conformance
workflow runs the pinned upstream Preview 1 and Preview 3 suites on Go and
TinyGo alongside the Preview 2 tests. A separate gate pins the WASI 0.2 WIT revision.
The root tests also instantiate the complete command and client import surfaces
generated from WASI v0.2.12 and v0.3.2. Regenerate these fixtures with
`bash cmd/wit-surface/regenerate-fixtures.sh <v0.2.12-checkout> <v0.3.2-checkout>`.

## License

Apache-2.0. See [LICENSE](./LICENSE).
