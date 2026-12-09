package main

import (
	"context"
	"fmt"
	"os"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wago"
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
	wagoRT := wago.NewRuntime()
	defer wagoRT.Close()
	rt, err := component.NewRuntime(ctx, wagoRT)
	if err != nil {
		return err
	}
	return wasi.Run(ctx, rt, wasm,
		wasi.WithArgs("read-only-preopen"),
		wasi.WithReadOnlyDir(directory, "/data"),
	)
}
