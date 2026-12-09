//go:build darwin || linux

package p2_test

import (
	"context"
	_ "embed"
	"fmt"
	"net/netip"
	"testing"
	"time"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/socketnet"
	"github.com/wago-org/wasi/p2"
)

//go:embed testdata/udp.wasm
var udpComponent []byte

func TestComponentSendsAndReceivesUDPWithSocketPolicy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rt, err := newTestComponentRuntime(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	peer, err := socketnet.ListenUDP(netip.MustParseAddrPort("127.0.0.1:0"))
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
		err := p2.WithInstance(ctx, rt, udpComponent, config, func(in *component.Instance) error {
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
		var msg [4]byte
		n, src, err := peer.ReadFromUDPAddrPort(msg[:])
		if err == nil && string(msg[:n]) != "ping" {
			err = fmt.Errorf("received %q, want ping", msg[:n])
		}
		if err == nil {
			_, err = peer.WriteToUDPAddrPort([]byte("pong"), src)
		}
		done <- err
	}()
	exercise(p2.Config{SocketPolicy: func(_ context.Context, operation p2.SocketOperation, requested netip.AddrPort) bool {
		switch operation {
		case p2.UDPBind:
			return requested == netip.MustParseAddrPort("127.0.0.1:0")
		case p2.UDPConnect, p2.UDPSend, p2.UDPReceive:
			return requested == addr
		default:
			return false
		}
	}}, 0)
	if t.Failed() {
		return
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
