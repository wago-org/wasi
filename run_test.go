package wasi_test

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wago"
	"github.com/wago-org/wasi"
	"github.com/wago-org/wasi/p2"
	"github.com/wago-org/wasi/p3"
)

// The import-only components use the pinned WASI WIT worlds and retain every
// import, so an omitted or incompatible binding stops instantiation.
//
//go:embed p2/testdata/imports-0.2.12.component.wasm
var preview2Imports []byte

//go:embed p3/testdata/imports-0.3.2.component.wasm
var preview3Imports []byte

func TestWITImportSurfaces(t *testing.T) {
	ctx := context.Background()
	rt, err := component.NewRuntime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	instantiate := func(*component.Instance) error { return nil }
	t.Run("preview2", func(t *testing.T) {
		if err := p2.WithInstance(ctx, rt, preview2Imports, p2.Config{}, instantiate); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("preview2-through-root", func(t *testing.T) {
		if err := wasi.WithInstance(ctx, rt, preview2Imports, wasi.CommandConfig{}, instantiate); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("preview3", func(t *testing.T) {
		if err := wasi.WithInstance(ctx, rt, preview3Imports, wasi.CommandConfig{}, instantiate); err != nil {
			t.Fatal(err)
		}
	})
}

func TestRunDetectsAllCommandPreviews(t *testing.T) {
	for _, test := range []struct {
		name, artifact, stdout, stderr string
		usesSources                    bool
	}{
		{"preview1", "p1/testdata/rust_smoke.wasm", "args=first;env=local;stdin=input;map=2;clock=true\n", "rust-wasip1-stderr\n", true},
		{"preview2", "p2/testdata/rust_smoke.component.wasm", "args=first;env=local;stdin=input;map=2;clock=true\n", "rust-wasip2-stderr\n", true},
		{"preview3", "p3/testdata/stdio.wasm", "input\n", "", false},
		{"preview3-sources", "testdata/command-sources.wasm", "", "", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			wasm, err := os.ReadFile(test.artifact)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			verify := func(run func(wasi.CommandConfig) error) {
				t.Helper()
				var stdout, stderr bytes.Buffer
				random := bytes.NewReader(bytes.Repeat([]byte{1, 2, 3, 4, 5, 6, 7, 8}, 16))
				initialRandom := random.Len()
				wallReads := 0
				if err := run(wasi.CommandConfig{
					Args: []string{"command", "first"}, Env: []string{"WAGO_FLAVOR=local"},
					Stdin: strings.NewReader("input\n"), Stdout: &stdout, Stderr: &stderr,
					WallClock: func() time.Time {
						wallReads++
						return time.Unix(123, 456)
					},
					Random: random,
				}); err != nil {
					t.Fatal(err)
				}
				if test.usesSources && (wallReads == 0 || random.Len() == initialRandom) {
					t.Errorf("command used clock %d times and read %d random bytes, want both sources used", wallReads, initialRandom-random.Len())
				}
				if stdout.String() != test.stdout || stderr.String() != test.stderr {
					t.Errorf("stdout = %q, stderr = %q; want %q and %q", &stdout, &stderr, test.stdout, test.stderr)
				}
			}
			workers := -1
			wantWorkers := 1
			if strings.HasPrefix(test.name, "preview3") ||
				runtime.Compiler == "tinygo" && strings.HasPrefix(test.name, "preview2") {
				wantWorkers = 0
			}
			observeWorkers := func(rt *wago.Runtime) {
				workers = rt.Config().FunctionWorkers()
			}
			verify(func(cfg wasi.CommandConfig) error {
				return wasi.Run(ctx, wasm, cfg, observeWorkers)
			})
			if workers != wantWorkers {
				t.Fatalf("Run used worker policy %d, want %d", workers, wantWorkers)
			}
			workers = -1
			commandBytes := append([]byte(nil), wasm...)
			command, err := wasi.NewCommand(ctx, commandBytes, observeWorkers)
			if err != nil {
				t.Fatal(err)
			}
			defer command.Close()
			if workers != wantWorkers {
				t.Fatalf("NewCommand used worker policy %d, want %d", workers, wantWorkers)
			}
			if wantWorkers == 0 {
				verify(func(cfg wasi.CommandConfig) error {
					return wasi.Run(ctx, wasm, cfg, wago.WithFunctionWorkers(1), observeWorkers)
				})
				if workers != 1 {
					t.Fatalf("Run with caller override used worker policy %d, want 1", workers)
				}
				override, err := wasi.NewCommand(ctx, wasm, wago.WithFunctionWorkers(1), observeWorkers)
				if err != nil {
					t.Fatal(err)
				}
				if err := override.Close(); err != nil {
					t.Fatal(err)
				}
				if workers != 1 {
					t.Fatalf("NewCommand with caller override used worker policy %d, want 1", workers)
				}
			}
			clear(commandBytes)
			for range 2 {
				verify(func(cfg wasi.CommandConfig) error { return command.Run(ctx, cfg) })
			}
			limited := wasi.CommandConfig{Limits: wasi.Limits{MaxPollInputs: 65537}}
			wantLimit := "MaxPollInputs exceeds 65536"
			if test.name == "preview1" {
				limited.Preview1Limits.MaxOpenFiles = 3
				hostPath, err := os.Getwd()
				if err != nil {
					t.Fatal(err)
				}
				limited.Mounts = []wasi.Preopen{{GuestPath: "/data", HostPath: hostPath, Read: true}}
				wantLimit = "preopens exceed maxOpenFiles 3"
			}
			if err := command.Run(ctx, limited); err == nil || !strings.Contains(err.Error(), wantLimit) {
				t.Fatalf("run with limits = %v, want %q", err, wantLimit)
			}

			if err := command.Close(); err != nil {
				t.Fatal(err)
			}
			if err := command.Run(ctx, wasi.CommandConfig{}); err == nil || !strings.Contains(err.Error(), "command is closed") {
				t.Fatalf("run after close = %v", err)
			}
			if err := command.Close(); err != nil {
				t.Fatalf("close twice: %v", err)
			}

			if test.name == "preview1" {
				return
			}
			rt, err := component.NewRuntime(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer rt.Close()
			cache := component.NewCompileCache()
			defer cache.Close(ctx)
			for range 2 {
				verify(func(cfg wasi.CommandConfig) error {
					return wasi.RunComponent(ctx, rt, wasm, cfg, component.WithCompileCache(cache))
				})
			}
		})
	}
}

func TestPreparedComponentExports(t *testing.T) {
	src, err := os.ReadFile("p3/testdata/stdio.wasm")
	if err != nil {
		t.Fatal(err)
	}
	guest, err := wasi.NewComponent(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	defer guest.Close()
	clear(src)
	names := guest.ExportNames()
	if len(names) != 1 || names[0] != "wasi:cli/run@0.3" {
		t.Fatalf("exports = %v, want [wasi:cli/run@0.3]", names)
	}
	interfaces := guest.InterfaceExports()
	if len(interfaces) != 1 || interfaces[0].Name != names[0] || interfaces[0].VersionSuffix != ".2" {
		t.Fatalf("interfaces = %v, want one command interface with suffix .2", interfaces)
	}
	if err := guest.Close(); err != nil {
		t.Fatal(err)
	}
	if guest.ExportNames() != nil || guest.InterfaceExports() != nil {
		t.Fatal("closed component returned exports")
	}
}

func TestPreparedComponentReusesBinaryWithDifferentHostImports(t *testing.T) {
	ctx := context.Background()
	wasm := bytes.Clone(reportClock)
	prepared, err := wasi.NewComponent(ctx, wasm)
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Close()
	clear(wasm)

	callbackError := errors.New("caller stopped")
	for _, want := range []error{callbackError, nil} {
		var resolution uint64
		report := component.WithDeclaredImport("app", "report-resolution", func(_ context.Context, args []component.Value) ([]component.Value, error) {
			resolution = args[0].(uint64)
			return nil, nil
		})
		err := prepared.WithInstance(ctx, wasi.CommandConfig{}, func(in *component.Instance) error {
			if _, err := in.Invoke(ctx, "report-clock"); err != nil {
				return err
			}
			return want
		}, report)
		if !errors.Is(err, want) || resolution != 1 {
			t.Fatalf("component reported %d ns, error %v, want 1 ns and error %v", resolution, err, want)
		}
	}
	var reported uint64
	report := component.WithHostProcedure("app", "report-resolution", func(_ context.Context, resolution uint64) error {
		reported = resolution
		return nil
	})
	resolution, err := component.OneResult[uint64](prepared.Call(ctx, wasi.CommandConfig{}, "report-clock", nil, component.WithStrictHostImports(), report))
	if err != nil || resolution != 1 || reported != 1 {
		t.Fatalf("direct call returned %d ns, reported %d ns, error %v, want 1 ns and 1 ns", resolution, reported, err)
	}
	if err := prepared.Close(); err != nil {
		t.Fatal(err)
	}
	err = prepared.WithInstance(ctx, wasi.CommandConfig{}, func(*component.Instance) error {
		t.Fatal("closed component called the callback")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "component is closed") {
		t.Fatalf("instantiating a closed component returned %v", err)
	}
}

func TestPreparedComponentAppliesCoreMemoryLimit(t *testing.T) {
	ctx := context.Background()
	wasm, err := os.ReadFile("p3/testdata/stdio.wasm")
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := wasi.NewComponentWithLimits(ctx, wasm, wasi.CoreLimits{MemoryBytes: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Close()

	err = prepared.WithInstance(ctx, wasi.CommandConfig{}, func(*component.Instance) error {
		t.Fatal("instantiated a core module beyond the memory limit")
		return nil
	})
	if !errors.Is(err, wago.ErrPermissionDenied) {
		t.Fatalf("core memory limit error = %v, want permission denied", err)
	}
}

func TestPreparedComponentKeepsConcurrentHostImportsSeparate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	prepared, err := wasi.NewComponent(ctx, reportClock)
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Close()

	imports := prepared.Imports()
	if len(imports) != 2 || imports[0].Name != "wasi:clocks/monotonic-clock@0.2.0" ||
		imports[1].Name != "app" || imports[1].Kind != component.ImportInstance {
		t.Fatalf("clock component imports = %v", imports)
	}
	members := prepared.ImportMembers("app")
	if len(members) != 1 || members[0].Name != "report-resolution" || members[0].Kind != component.ImportFunction {
		t.Fatalf("app members = %v", members)
	}

	const guests = 4
	ready := make(chan struct{}, guests)
	start := make(chan struct{})
	results := make(chan error, guests)
	for range guests {
		go func() {
			calls := 0
			report := component.WithDeclaredImport("app", "report-resolution", func(_ context.Context, _ []component.Value) ([]component.Value, error) {
				calls++
				return nil, nil
			})
			err := prepared.WithInstance(ctx, wasi.CommandConfig{}, func(in *component.Instance) error {
				ready <- struct{}{}
				<-start
				_, err := in.Invoke(ctx, "report-clock")
				return err
			}, report)
			if err != nil {
				results <- err
				return
			}
			if calls != 1 {
				results <- fmt.Errorf("callback ran %d times, want 1", calls)
				return
			}
			results <- nil
		}()
	}
	for range guests {
		select {
		case <-ready:
		case err := <-results:
			close(start)
			t.Fatalf("guest failed to instantiate: %v", err)
		case <-ctx.Done():
			close(start)
			t.Fatal(ctx.Err())
		}
	}
	close(start)
	for range guests {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
}

func TestPreparedComponentRejectsNewInstancesWhileClosing(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	prepared, err := wasi.NewComponent(ctx, reportClock)
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Close()
	permit := make(chan struct{}, 1)
	defer close(permit)
	report := component.WithDeclaredImport("app", "report-resolution", func(context.Context, []component.Value) ([]component.Value, error) {
		return nil, nil
	})

	entered := make(chan struct{})
	active := make(chan error, 1)
	go func() {
		active <- prepared.WithInstance(ctx, wasi.CommandConfig{}, func(in *component.Instance) error {
			close(entered)
			<-permit
			_, err := in.Invoke(ctx, "report-clock")
			return err
		}, report)
	}()
	select {
	case <-entered:
	case err := <-active:
		t.Fatalf("active instance failed to start: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	closed := make(chan error, 1)
	go func() { closed <- prepared.Close() }()
	probe := make(chan error, 1)
	go func() {
		for ctx.Err() == nil {
			err := prepared.WithInstance(ctx, wasi.CommandConfig{}, func(*component.Instance) error { return nil }, report)
			if err != nil {
				probe <- err
				return
			}
		}
		probe <- ctx.Err()
	}()
	select {
	case err := <-closed:
		t.Fatalf("Close returned before the active instance completed: %v", err)
	case err := <-probe:
		if err == nil || !strings.Contains(err.Error(), "component is closed") {
			t.Fatalf("new instance during Close returned %v", err)
		}
	case <-ctx.Done():
		t.Fatal("Close blocked admission while an instance was active")
	}

	permit <- struct{}{}
	if err := <-active; err != nil {
		t.Fatalf("active instance failed during Close: %v", err)
	}
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
}

func TestPreparedPreview1CommandRejectsNewRunsWhileClosing(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wasm, err := os.ReadFile("p1/testdata/rust_smoke.wasm")
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := wasi.NewCommand(ctx, wasm)
	if err != nil {
		t.Fatal(err)
	}
	defer cmd.Close()
	entered := make(chan struct{})
	permit := make(chan struct{}, 1)
	defer close(permit)
	active := make(chan error, 1)
	var clockOnce sync.Once
	go func() {
		active <- cmd.Run(ctx, wasi.CommandConfig{
			Args:   []string{"command", "first"},
			Env:    []string{"WAGO_FLAVOR=local"},
			Stdin:  strings.NewReader("input\n"),
			Random: bytes.NewReader(make([]byte, 128)),
			WallClock: func() time.Time {
				clockOnce.Do(func() {
					close(entered)
					<-permit
				})
				return time.Unix(123, 456)
			},
		})
	}()
	select {
	case <-entered:
	case err := <-active:
		t.Fatalf("active command returned before reaching the clock: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	closed := make(chan error, 1)
	go func() { closed <- cmd.Close() }()
	probe := make(chan error, 1)
	go func() {
		for ctx.Err() == nil {
			// Component options fail before executing any guest code, so this
			// checks admission without launching another Preview 1 instance.
			err := cmd.Run(ctx, wasi.CommandConfig{}, component.WithStrictHostImports())
			if err == nil || !strings.Contains(err.Error(), "require a Preview 2 or Preview 3 command") {
				probe <- err
				return
			}
		}
		probe <- ctx.Err()
	}()
	select {
	case err := <-closed:
		t.Fatalf("Close returned before the active command completed: %v", err)
	case err := <-probe:
		if err == nil || !strings.Contains(err.Error(), "command is closed") {
			t.Fatalf("new Preview 1 run during Close returned %v", err)
		}
	case <-ctx.Done():
		t.Fatal("Close blocked admission while a Preview 1 command was active")
	}

	permit <- struct{}{}
	if err := <-active; err != nil {
		t.Fatalf("active command failed during Close: %v", err)
	}
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
}

func TestNewCommandRequiresCommandExport(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		wasm []byte
		want string
	}{
		{[]byte("\x00asm\x01\x00\x00\x00"), "does not export _start"},
		{preview2Imports, "no WASI command export"},
		{preview3Imports, "no WASI command export"},
	} {
		command, err := wasi.NewCommand(ctx, test.wasm)
		if command != nil {
			command.Close()
			t.Fatal("accepted a binary with no WASI command export")
		}
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("NewCommand error = %v, want %q", err, test.want)
		}
	}
}

//go:embed testdata/aliased-clocks-command.wasm
var aliasedClocksCommand []byte

func TestCommandBindsSeparateWASIInterfaceAliases(t *testing.T) {
	ctx := context.Background()
	command, err := wasi.NewCommand(ctx, aliasedClocksCommand)
	if err != nil {
		t.Fatal(err)
	}
	defer command.Close()
	for _, tc := range []struct {
		resolution uint64
		exitCode   uint32
	}{{250, 0}, {500, 1}, {250, 0}} {
		var calls int
		clock := component.WithDeclaredImport("custom-clock", "get-resolution", func(context.Context, []component.Value) ([]component.Value, error) {
			calls++
			return []component.Value{tc.resolution}, nil
		})
		err := command.Run(ctx, wasi.CommandConfig{}, component.WithStrictHostImports(), clock)
		if code, ok := wasi.ExitCode(err); !ok || code != tc.exitCode || calls != 1 {
			t.Fatalf("resolution %d: exit %d, calls %d, error %v; want exit %d and one call", tc.resolution, code, calls, err, tc.exitCode)
		}
	}
}

type commandProbeService struct{ called bool }

func (s *commandProbeService) WithInstance(context.Context, []byte, func(*component.Instance) error, ...component.Option) error {
	s.called = true
	return errors.New("unexpected component instantiation")
}

func TestPreviewRunnersRejectNonCommandBeforeInstantiation(t *testing.T) {
	ctx := context.Background()
	service := new(commandProbeService)
	for _, err := range []error{
		p2.Run(ctx, service, preview2Imports, p2.Config{}),
		p3.Run(ctx, service, preview3Imports, p3.Config{}),
	} {
		if err == nil || !strings.Contains(err.Error(), "does not export wasi:cli/run") {
			t.Fatalf("non-command error = %v", err)
		}
	}
	if service.called {
		t.Fatal("a preview runner instantiated a component without a command export")
	}
}

func TestExitCode(t *testing.T) {
	cleanup := errors.New("close failed")
	for _, tc := range []struct {
		name string
		err  error
		code uint32
		ok   bool
	}{
		{"success", nil, 0, true},
		{"preview1", fmt.Errorf("run: %w", &wago.ExitError{Code: -1}), ^uint32(0), true},
		{"preview2", &p2.ExitError{Code: 17}, 17, true},
		{"preview3", errors.Join(&p3.ExitError{Code: 42}, cleanup), 42, true},
		{"host failure", cleanup, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if code, ok := wasi.ExitCode(tc.err); code != tc.code || ok != tc.ok {
				t.Fatalf("ExitCode(%v) = %d, %t; want %d, %t", tc.err, code, ok, tc.code, tc.ok)
			}
		})
	}
}
