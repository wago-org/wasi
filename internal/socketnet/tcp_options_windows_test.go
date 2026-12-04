package socketnet

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestWindowsBoundTCPOptionsAndAddresses(t *testing.T) {
	loopback := netip.MustParseAddrPort("127.0.0.1:0")
	server, err := BindTCP(loopback)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	serverAddr := server.LocalAddrPort()
	listener, err := server.Listen(8)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if listener.LocalAddrPort() != serverAddr || serverAddr.Port() == 0 {
		t.Fatalf("listening address = %v, original bound address %v", listener.LocalAddrPort(), serverAddr)
	}
	if err := listener.SetBacklog(16); err != nil {
		t.Fatal(err)
	}

	client, err := BindTCP(loopback)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	clientAddr := client.LocalAddrPort()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := client.Connect(ctx, serverAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if conn.LocalAddrPort() != clientAddr || conn.RemoteAddrPort() != serverAddr {
		t.Fatalf("connected endpoints = %v -> %v, want %v -> %v",
			conn.LocalAddrPort(), conn.RemoteAddrPort(), clientAddr, serverAddr)
	}
	if err := client.Close(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("closing consumed binding = %v", err)
	}
	deadline, _ := ctx.Deadline()
	if err := listener.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	peer, err := listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if peer.RemoteAddrPort() != clientAddr {
		t.Fatalf("accepted address = %v, want %v", peer.RemoteAddrPort(), clientAddr)
	}
	for _, tc := range []struct {
		option TCPOption
		value  uint64
	}{
		{KeepAlive, 1},
		{HopLimit, 79},
	} {
		if err := conn.SetTCPOption(tc.option, false, tc.value); err != nil {
			t.Fatalf("set option %d: %v", tc.option, err)
		}
		if got, err := conn.GetTCPOption(tc.option, false); err != nil || got != tc.value {
			t.Fatalf("get option %d = (%d, %v), want %d", tc.option, got, err, tc.value)
		}
	}
}
