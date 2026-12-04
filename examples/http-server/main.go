package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"time"

	"github.com/wago-org/wasi"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "Host TCP address")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: http-server [-listen HOST:PORT] COMPONENT.wasm")
		os.Exit(2)
	}
	if err := serve(*listen, flag.Arg(0)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func serve(address, path string) error {
	addr, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	wasm, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	handler, err := wasi.PrepareHTTPHandler(context.Background(), wasm, wasi.CommandConfig{})
	if err != nil {
		return err
	}
	defer handler.Close()

	listener, err := wasi.ListenTCP(addr)
	if err != nil {
		return err
	}
	fmt.Printf("Serving on http://%s\n", listener.Addr())
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	return server.Serve(listener)
}
