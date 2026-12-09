package main

import (
	"context"
	_ "embed"
	"os"
	"path/filepath"
	"testing"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wago"
	"github.com/wago-org/wasi"
)

//go:embed command.wasm
var command []byte

func TestReadOnlyPreopen(t *testing.T) {
	ctx := context.Background()
	directory := t.TempDir()

	// Failure to open the read target must be reported as a command failure.
	if code, ok := wasi.ExitCode(run(ctx, command, directory)); !ok || code != 1 {
		t.Fatalf("missing file exit = (%d, %t), want (1, true)", code, ok)
	}
	const message = "hello from the mounted directory"
	file := filepath.Join(directory, "message.txt")
	if err := os.WriteFile(file, []byte(message), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, command, directory); err != nil {
		t.Fatalf("run with a read-only preopen: %v", err)
	}

	// The guest detects when the host grants write access by mistake.
	wagoRT := wago.NewRuntime()
	defer wagoRT.Close()
	rt, err := component.NewRuntime(ctx, wagoRT)
	if err != nil {
		t.Fatal(err)
	}
	err = wasi.Run(ctx, rt, command, wasi.WithReadWriteDir(directory, "/data"))
	if code, ok := wasi.ExitCode(err); !ok || code != 1 {
		t.Fatalf("writable mount returned %v, want guest exit status 1", err)
	}
	data, err := os.ReadFile(file)
	if err != nil || string(data) != message {
		t.Fatalf("file after both runs = %q, %v", data, err)
	}
}
