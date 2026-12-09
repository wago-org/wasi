//go:build darwin || linux || windows

package p1_test

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"net/netip"
	"testing"
	"time"

	"github.com/wago-org/wasi/internal/socketnet"
	"github.com/wago-org/wasi/p1"
)

//go:embed testdata/tcp.wasm
var tcpCommand []byte

type loopbackListener struct {
	addr   netip.AddrPort
	config p1.Config
	closed func() bool
}

func TestRunUsesPreopenedTCPSocket(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	listener := openLoopbackListener(t)
	done := make(chan error, 1)
	go func() {
		done <- p1.Run(ctx, newTestWagoRuntime(t), tcpCommand, listener.config)
	}()
	conn, err := socketnet.DialTCP(ctx, netip.AddrPort{}, listener.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte("pi")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Millisecond)
	if _, err := conn.Write([]byte("ng")); err != nil {
		t.Fatalf("write final fragment: %v, guest: %v", err, <-done)
	}
	reply, err := io.ReadAll(conn)
	if err != nil || string(reply) != "pong" {
		t.Fatal(fmt.Errorf("received %q, want pong: %v, guest: %v", reply, err, <-done))
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !listener.closed() {
		t.Fatal("P1 Run left its preopened socket open")
	}
}
