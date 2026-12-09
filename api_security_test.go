package wasi_test

import (
	"bytes"
	"context"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"testing"

	"github.com/wago-org/wasi"
	"github.com/wago-org/wasi/p2"
)

func TestOptionValidationRejectsInvalidInputs(t *testing.T) {
	ctx := context.Background()
	wasm, err := os.ReadFile("p1/testdata/rust_smoke.wasm")
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		opt  wasi.Option
		want string
	}{
		{"empty env key", wasi.WithEnv("", "v"), "invalid environment variable key"},
		{"env key with equals", wasi.WithEnv("A=B", "v"), "invalid environment variable key"},
		{"env key with NUL", wasi.WithEnv("A\x00B", "v"), "invalid environment variable key"},
		{"env value with NUL", wasi.WithEnv("A", "val\x00ue"), "NUL byte"},
		{"arg with NUL", wasi.WithArgs("cmd", "bad\x00arg"), "NUL byte"},
		{"empty host dir", wasi.WithReadOnlyDir("", "/data"), "empty host directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := wasi.Run(ctx, mustTestComponentRuntime(t, ctx), wasm, tc.opt)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Run error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestCommandDefaultOptionsAndEnvMap(t *testing.T) {
	ctx := context.Background()
	wasm, err := os.ReadFile("p1/testdata/rust_smoke.wasm")
	if err != nil {
		t.Fatal(err)
	}

	cmd, err := wasi.NewCommand(ctx, mustTestComponentRuntime(t, ctx), wasm,
		wasi.WithArgs("command", "first"),
		wasi.WithEnvMap(map[string]string{"WAGO_FLAVOR": "local"}),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer cmd.Close()

	var stdout, stderr bytes.Buffer
	err = cmd.Run(ctx,
		wasi.WithStdin(strings.NewReader("input\n")),
		wasi.WithStdout(&stdout),
		wasi.WithStderr(&stderr),
	)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "args=first;env=local;stdin=input;") {
		t.Fatalf("unexpected stdout: %q", stdout.String())
	}
}

func TestHTTPTransportRejectsZonedIPv6(t *testing.T) {
	ctx := context.Background()
	transport, err := wasi.NewHTTPTransport(wasi.WithTransportPolicy(func(context.Context, wasi.SocketOperation, netip.AddrPort) bool {
		return true
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer transport.CloseIdleConnections()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://[fe80::1%25eth0]:80/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := transport.RoundTrip(req); err == nil {
		t.Fatal("expected zoned IPv6 request to be rejected")
	}
}

func TestP2ConfigSizeLimit(t *testing.T) {
	oversized := append([]byte(`{"env":["A=`), bytes.Repeat([]byte("x"), 260<<10)...)
	oversized = append(oversized, []byte(`"]}`)...)
	if err := p2.Provider().ValidateConfig(oversized); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized P2 config error = %v, want size limit error", err)
	}
}

func TestNilReceiversDoNotPanic(t *testing.T) {
	var cmd *wasi.Command
	if err := cmd.Close(); err != nil {
		t.Fatalf("nil Command.Close: %v", err)
	}
	if err := cmd.Run(context.Background()); err == nil {
		t.Fatal("expected error from nil Command.Run")
	}

	var comp *wasi.Component
	if err := comp.Close(); err != nil {
		t.Fatalf("nil Component.Close: %v", err)
	}

	var handler *wasi.HTTPHandler
	if err := handler.Close(); err != nil {
		t.Fatalf("nil HTTPHandler.Close: %v", err)
	}
}
