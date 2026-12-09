<div align="center">
  <h1><code>wasi</code></h1>
  <p>WASI Preview 1, Preview 2, and Preview 3 for Wago — simple, secure by default.</p>
</div>

`github.com/wago-org/wasi` runs WASI Preview 1 core modules and WASI Preview 2
and Preview 3 components (commands, HTTP servers, and custom worlds) on Wago.

**Secure by default:** stdin is EOF, stdout/stderr are discarded, the guest
environment is empty, no host directories are visible, and DNS/sockets/HTTP are
denied until you explicitly grant them.

## Install

```sh
go get github.com/wago-org/wasi
```

Or add the plugin to a Wago CLI project:

```sh
wago add wago-org/wasi
```

## Run a WASI command

Create and configure your own `*wago.Runtime` and `*component.Runtime`, then pass it to `wasi.Run` (which auto-detects Preview 1, Preview 2, or Preview 3 from the binary):

```go
wagoRT := wago.NewRuntime()
defer wagoRT.Close()

rt, err := component.NewRuntime(ctx, wagoRT)
if err != nil {
    return err
}

err = wasi.Run(ctx, rt, wasm,
    wasi.WithArgs("my-app", "--verbose"),
    wasi.WithEnv("MODE", "production"),
    wasi.WithStdout(os.Stdout),
    wasi.WithStderr(os.Stderr),
    wasi.WithReadOnlyDir("./data", "/data"),
)
```

For core-only Preview 1 modules without a Component Model runtime, call `p1.Run(ctx, wagoRT, wasm, cfg)` or `p1.RunCompiled(ctx, wagoRT, mod, cfg)` directly.

Read the guest exit code across all three previews with `wasi.ExitCode(err)`:

```go
if code, ok := wasi.ExitCode(err); ok {
    fmt.Printf("exited with status %d\n", code)
}
```

For repeated runs, compile once with `wasi.NewCommand`. Each `Run` gets a fresh
guest instance and reuses the compiled code:

```go
cmd, err := wasi.NewCommand(ctx, rt, wasm,
    wasi.WithReadOnlyDir("./data", "/data"),
)
if err != nil {
    return err
}
defer cmd.Close()

err = cmd.Run(ctx,
    wasi.WithArgs("my-app", "first"),
    wasi.WithStdout(&buf),
)
```

## Run a WASI HTTP component

`wasi.NewHTTPHandler` serves Preview 2 or Preview 3 HTTP components with Go's
standard `net/http`. Each request gets a fresh instance and reuses compiled code:

```go
handler, err := wasi.NewHTTPHandler(ctx, rt, wasm)
if err != nil {
    return err
}
defer handler.Close()

http.ListenAndServe(":8080", handler)
```

To allow outbound HTTP requests to specific endpoints, build a policy-enforcing
transport with `wasi.NewHTTPTransport`:

```go
transport, err := wasi.NewHTTPTransport(
    wasi.WithTransportTCP(netip.MustParseAddrPort("127.0.0.1:9000")),
)
if err != nil {
    return err
}
defer transport.CloseIdleConnections()

handler, err := wasi.NewHTTPHandler(ctx, rt, wasm, wasi.WithHTTPClient(transport))
```

## Run a custom WASI component

Use `wasi.NewComponent` for components with custom exports or host functions.
WASI interfaces are linked automatically; add your own Go functions with
`wasi.WithHostFunc` or `wasi.WithImports`:

```go
comp, err := wasi.NewComponent(ctx, rt, wasm,
    wasi.WithHostFunc("app", "report-resolution", func(resolution uint64) {
        fmt.Printf("monotonic clock resolution: %d ns\n", resolution)
    }),
)
if err != nil {
    return err
}
defer comp.Close()

resolution, err := component.Call[uint64](ctx, comp, "report-clock")
```

For multiple calls on the same instance or per-call options, use `comp.WithInstance`:

```go
err = comp.WithInstance(ctx, func(in *component.Instance) error {
    _, err := in.Call(ctx, "step")
    return err
}, wasi.WithStdout(&buf))
```

## Options reference

All entry points (`Run`, `NewCommand`, `NewComponent`, `NewHTTPHandler`) share
the same `wasi.Option` type:

| Category | Options |
| --- | --- |
| Stdio | `WithStdin(r)`, `WithStdout(w)`, `WithStderr(w)`, `WithInheritStdio()` |
| Args & Env | `WithArgs(args...)`, `WithEnv(key, value)`, `WithEnvMap(m)` |
| Filesystem | `WithReadOnlyDir(host, guest)`, `WithReadWriteDir(host, guest)`, `WithMount(preopen)`, `WithInitialCWD(path)` |
| Clocks & Random | `WithWallClock(fn)`, `WithTimezone(loc)`, `WithRandom(r)` |
| Networking & HTTP | `WithAllowTCP(addrs...)`, `WithSocketPolicy(fn)`, `WithDNS(fn)`, `WithHTTPClient(rt)`, `WithHTTPNext(rt)` |
| Custom Host Imports | `WithImports(imp)`, `WithHostFunc(iface, name, fn)`, `WithComponentOptions(opts...)` |
| Resource Limits | `WithLimits(l)`, `WithPreview1Limits(l)` |

## Security and confinement

- **No ambient authority:** environment, filesystem, stdio, DNS, sockets, and
  HTTP are all closed/denied by default.
- **Confined filesystem traversal:** preopens use Linux `openat2`/`RESOLVE_BENEATH`,
  macOS pinned-parent `O_NOFOLLOW` descriptor walks, and Windows root-relative
  NT handles. Path `..` restarts and symlink hops are strictly bounded.
- **Per-instance quotas:** descriptors, streams, directory streams, pollables,
  async clock timers, iovecs, and aggregate buffers are all bounded.
- **Strict host imports:** missing component imports fail closed before guest
  code runs.

## Test

```sh
go test ./...
go test -race ./...
go vet ./...
```

## License

Apache-2.0. See [LICENSE](./LICENSE).
