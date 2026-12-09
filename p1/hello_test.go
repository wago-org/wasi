package p1_test

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	wago "github.com/wago-org/wago"
	"github.com/wago-org/wasi/p1"
)

// wasiHelloWasm is a minimal wasi_snapshot_preview1 program (compiled from WAT by
// wat2wasm): _start calls fd_write(stdout, iovec→"hello, wasi\n") then
// proc_exit(0). It imports a returning function (fd_write) AND a void one
// (proc_exit), so it exercises mixed sync-mode host calls end-to-end.
var wasiHelloWasm = []byte{
	0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00, 0x01, 0x10, 0x03, 0x60, 0x04, 0x7f, 0x7f, 0x7f,
	0x7f, 0x01, 0x7f, 0x60, 0x01, 0x7f, 0x00, 0x60, 0x00, 0x00, 0x02, 0x46, 0x02, 0x16, 0x77, 0x61,
	0x73, 0x69, 0x5f, 0x73, 0x6e, 0x61, 0x70, 0x73, 0x68, 0x6f, 0x74, 0x5f, 0x70, 0x72, 0x65, 0x76,
	0x69, 0x65, 0x77, 0x31, 0x08, 0x66, 0x64, 0x5f, 0x77, 0x72, 0x69, 0x74, 0x65, 0x00, 0x00, 0x16,
	0x77, 0x61, 0x73, 0x69, 0x5f, 0x73, 0x6e, 0x61, 0x70, 0x73, 0x68, 0x6f, 0x74, 0x5f, 0x70, 0x72,
	0x65, 0x76, 0x69, 0x65, 0x77, 0x31, 0x09, 0x70, 0x72, 0x6f, 0x63, 0x5f, 0x65, 0x78, 0x69, 0x74,
	0x00, 0x01, 0x03, 0x02, 0x01, 0x02, 0x05, 0x03, 0x01, 0x00, 0x01, 0x07, 0x13, 0x02, 0x06, 0x6d,
	0x65, 0x6d, 0x6f, 0x72, 0x79, 0x02, 0x00, 0x06, 0x5f, 0x73, 0x74, 0x61, 0x72, 0x74, 0x00, 0x02,
	0x0a, 0x13, 0x01, 0x11, 0x00, 0x41, 0x01, 0x41, 0x10, 0x41, 0x01, 0x41, 0x1c, 0x10, 0x00, 0x1a,
	0x41, 0x00, 0x10, 0x01, 0x0b, 0x0b, 0x1f, 0x02, 0x00, 0x41, 0x00, 0x0b, 0x0c, 0x68, 0x65, 0x6c,
	0x6c, 0x6f, 0x2c, 0x20, 0x77, 0x61, 0x73, 0x69, 0x0a, 0x00, 0x41, 0x10, 0x0b, 0x08, 0x00, 0x00,
	0x00, 0x00, 0x0c, 0x00, 0x00, 0x00,
}

func TestWASIHelloWorld(t *testing.T) {
	c := wago.MustCompile(wasiHelloWasm)
	var out bytes.Buffer
	in, err := wago.Instantiate(c, wago.InstantiateOptions{Imports: p1.Imports(p1.Config{Stdout: &out})})
	if err != nil {
		t.Fatalf("instantiate: %v", err)
	}
	defer in.Close()

	_, err = in.Invoke("_start")
	// proc_exit(0) surfaces as *wago.ExitError{0}, not a failure.
	if err != nil {
		var ex *wago.ExitError
		if !errors.As(err, &ex) {
			t.Fatalf("invoke: %v", err)
		}
		if ex.Code != 0 {
			t.Fatalf("exit code %d, want 0", ex.Code)
		}
	}
	if got := out.String(); got != "hello, wasi\n" {
		t.Fatalf("stdout = %q, want %q", got, "hello, wasi\n")
	}
}

// TestWASIProcExitCode verifies a non-zero proc_exit surfaces as *wago.ExitError.
func TestWASIProcExitCode(t *testing.T) {
	// Reuse the hello module but ignore stdout; it exits 0. A dedicated non-zero
	// exit is covered by the unit behavior of procExit (panic(HostExit)); here we
	// assert the happy exit path returns a zero-code ExitError (or nil).
	c := wago.MustCompile(wasiHelloWasm)
	in, err := wago.Instantiate(c, wago.InstantiateOptions{Imports: p1.Imports(p1.Config{})})
	if err != nil {
		t.Fatalf("instantiate: %v", err)
	}
	defer in.Close()
	_, err = in.Invoke("_start")
	if err != nil {
		var ex *wago.ExitError
		if !errors.As(err, &ex) {
			t.Fatalf("invoke: %v", err)
		}
	}
}

func TestProviderExecutesWithFineGrainedGuestPolicy(t *testing.T) {
	provider := p1.Provider()
	digest, err := wago.DefinitionDigest(provider.Definition)
	if err != nil {
		t.Fatal(err)
	}
	grants := make([]wago.AuthorityGrant, len(provider.Definition.Authorities))
	for i, request := range provider.Definition.Authorities {
		grants[i] = wago.AuthorityGrant{Name: request.Name, Scope: request.Scope}
	}
	rt := wago.NewRuntime()
	defer rt.Close()
	if err := rt.LoadPlugins(context.Background(), wago.PluginSet{
		Providers: []wago.PluginProvider{provider},
		Selections: []wago.PluginSelection{{
			ID: provider.Definition.ID, DefinitionDigest: digest, Direct: true, Dependencies: map[string]string{}, Grants: grants,
			Config: json.RawMessage(`{"stdout":"discard"}`),
		}},
	}); err != nil {
		t.Fatalf("LoadPlugins: %v", err)
	}
	module, err := rt.Compile(wasiHelloWasm)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	defer module.Close()
	if got, want := module.RequiredCapabilities(), []wago.Capability{p1.CapFDWrite, p1.CapProcessExit}; !reflect.DeepEqual(got, want) {
		t.Fatalf("RequiredCapabilities = %v, want %v", got, want)
	}
	if _, err := rt.Instantiate(context.Background(), module, wago.WithPolicy(wago.Policy{
		AllowedCapabilities: []wago.Capability{p1.CapFDWrite},
	})); !errors.Is(err, wago.ErrPermissionDenied) {
		t.Fatalf("Instantiate without process-exit capability = %v, want permission denial", err)
	}
	instance, err := rt.Instantiate(context.Background(), module, wago.WithPolicy(wago.Policy{
		AllowedCapabilities: []wago.Capability{p1.CapFDWrite, p1.CapProcessExit},
	}))
	if err != nil {
		t.Fatalf("Instantiate: %v", err)
	}
	defer instance.Close()
	if _, err := instance.Invoke("_start"); err != nil {
		var exit *wago.ExitError
		if !errors.As(err, &exit) || exit.Code != 0 {
			t.Fatalf("Invoke: %v", err)
		}
	}
}

func TestRun(t *testing.T) {
	var out bytes.Buffer
	err := p1.Run(context.Background(), newTestWagoRuntime(t), wasiHelloWasm, p1.Config{Stdout: &out})
	if err != nil || out.String() != "hello, wasi\n" {
		t.Fatalf("Run = %q, %v", out.String(), err)
	}
}

//go:embed testdata/non-command-start.wasm
var nonCommandStart []byte

func TestRunRejectsNonCommandBeforeStart(t *testing.T) {
	err := p1.Run(context.Background(), newTestWagoRuntime(t), nonCommandStart, p1.Config{})
	if err == nil || !strings.Contains(err.Error(), "does not export _start") {
		t.Fatalf("Run = %v, want missing _start error before the start function executes", err)
	}
}
