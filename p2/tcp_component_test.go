package p2_test

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"net/netip"
	"testing"
	"time"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/socketnet"
	"github.com/wago-org/wasi/p2"
)

//go:embed testdata/tcp.wasm
var tcpComponent []byte

func TestComponentConnectsTCPWithSocketPolicy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rt, err := newTestComponentRuntime(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	peer, err := socketnet.ListenTCP(netip.MustParseAddrPort("127.0.0.1:0"))
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	deadline, _ := ctx.Deadline()
	if err := peer.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	addr := peer.LocalAddrPort()
	exercise := func(config p2.Config, want uint32) {
		t.Helper()
		err := p2.WithInstance(ctx, rt, tcpComponent, config, func(in *component.Instance) error {
			got, err := in.Call(ctx, "exercise", uint32(addr.Port()))
			if err == nil && (len(got) != 1 || got[0] != want) {
				t.Errorf("exercise returned %v, want [%d]", got, want)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	exercise(p2.Config{}, 1)
	exercise(p2.Config{SocketPolicy: func(context.Context, p2.SocketOperation, netip.AddrPort) bool {
		return false
	}}, 31)

	done := make(chan error, 1)
	go func() {
		conn, err := peer.AcceptTCP()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		if err := conn.SetDeadline(deadline); err != nil {
			done <- err
			return
		}
		var msg [4]byte
		if _, err := io.ReadFull(conn, msg[:]); err != nil {
			done <- err
			return
		}
		if string(msg[:]) != "ping" {
			done <- fmt.Errorf("received %q, want ping", msg)
			return
		}
		_, err = conn.Write([]byte("pong"))
		done <- err
	}()
	exercise(p2.Config{SocketPolicy: func(_ context.Context, operation p2.SocketOperation, requested netip.AddrPort) bool {
		return operation == p2.TCPConnect && requested == addr
	}}, 0)
	if t.Failed() {
		return
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
