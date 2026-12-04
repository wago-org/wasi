package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/wago-org/wasi"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: read-only-preopen command.wasm HOST_DIRECTORY")
		os.Exit(2)
	}

	wasm, err := os.ReadFile(os.Args[1])
	if err == nil {
		err = run(context.Background(), wasm, os.Args[2])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("Opened /data/message.txt for reading. Write access was denied.")
}

func run(ctx context.Context, wasm []byte, directory string) error {
	hostPath, err := filepath.Abs(directory)
	if err != nil {
		return err
	}
	return wasi.Run(ctx, wasm, wasi.CommandConfig{
		Args: []string{"read-only-preopen"},
		Mounts: []wasi.Preopen{{
			GuestPath: "/data",
			HostPath:  hostPath,
			Read:      true,
		}},
	})
}
