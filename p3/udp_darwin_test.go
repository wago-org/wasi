package p3

import (
	"context"
	"net/netip"
	"testing"
	"time"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/socketnet"
	"github.com/wago-org/wasi/internal/wasiip"
)

func TestUDPDisconnectPreservesExplicitLocalAddress(t *testing.T) {
	for _, tc := range []struct {
		family uint32
		bind   string
	}{
		{0, "127.0.0.1:0"},
		{1, "[::1]:0"},
	} {
		t.Run(tc.bind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			allow := func(context.Context, SocketOperation, netip.AddrPort) bool { return true }
			address := netip.MustParseAddrPort(tc.bind)
			socket := &udpSocket{family: tc.family, readBuf: 64 << 10, sendBuf: 64 << 10}
			if result := socket.bind(ctx, allow, address); result.IsErr {
				t.Fatalf("bind: %+v", result)
			}
			defer socket.conn.Close()
			local := socket.local
			openPeer := func() *socketnet.UDPConn {
				peer, err := socketnet.ListenUDP(address)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = peer.Close() })
				deadline, _ := ctx.Deadline()
				if err := peer.SetDeadline(deadline); err != nil {
					t.Fatal(err)
				}
				return peer
			}
			peer, other := openPeer(), openPeer()
			if result := socket.associate(peer.LocalAddrPort()); result.IsErr {
				t.Fatalf("connect: %+v", result)
			}
			if result := udpSend(allow)(socket, ctx, []component.Value{[]byte("out"), nil}); result.IsErr {
				t.Fatalf("send through associated socket: %+v", result)
			}
			var buf [3]byte
			n, source, err := peer.ReadFromUDPAddrPort(buf[:])
			if err != nil || source != local || string(buf[:n]) != "out" {
				t.Fatalf("peer read %q from %s, err %v, want out from %s", buf[:n], source, err, local)
			}
			if _, err := other.WriteToUDPAddrPort([]byte("other"), local); err != nil {
				t.Fatal(err)
			}
			if _, err := peer.WriteToUDPAddrPort([]byte("peer"), local); err != nil {
				t.Fatal(err)
			}
			checkReceive := func(want string, from netip.AddrPort) {
				t.Helper()
				result := udpReceive(allow)(socket, ctx, nil)
				if result.IsErr {
					t.Fatalf("receive: %+v", result)
				}
				packet := result.Payload.([]component.Value)
				if got, source := string(packet[0].([]byte)), wasiip.DecodeSocketAddress(packet[1]); got != want || source != from {
					t.Fatalf("received %q from %s, want %q from %s", got, source, want, from)
				}
			}
			checkReceive("peer", peer.LocalAddrPort())
			if result := udpDisconnect(socket, ctx, nil); result.IsErr {
				t.Fatalf("disconnect: %+v", result)
			}
			if socket.local != local || socket.peer.IsValid() {
				t.Fatalf("disconnect local %s, peer %s, want %s and no peer", socket.local, socket.peer, local)
			}
			if _, err := other.WriteToUDPAddrPort([]byte("next"), local); err != nil {
				t.Fatal(err)
			}
			checkReceive("next", other.LocalAddrPort())
		})
	}
}
