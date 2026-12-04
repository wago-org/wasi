package core

import (
	"context"
	"io"
	"net/netip"
	"testing"
	"time"

	"github.com/wago-org/wasi/internal/socketnet"
	"golang.org/x/sys/windows"
)

func openWindowsLoopbackSocket(t *testing.T, kind int) (*fdEntry, int) {
	t.Helper()
	var data windows.WSAData
	if err := windows.WSAStartup(0x0202, &data); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = windows.WSACleanup() })
	handle, err := windows.Socket(windows.AF_INET, kind, 0)
	if err != nil {
		t.Fatal(err)
	}
	owned := true
	defer func() {
		if owned {
			_ = windows.Closesocket(handle)
		}
	}()
	if err := windows.Bind(handle, &windows.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}
	if kind == windows.SOCK_STREAM {
		if err := windows.Listen(handle, 1); err != nil {
			t.Fatal(err)
		}
	}
	address, err := windows.Getsockname(handle)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := windowsSocketEntry(handle, nil)
	if err != nil {
		t.Fatal(err)
	}
	owned = false
	t.Cleanup(func() { _ = entry.closeFile() })
	return entry, address.(*windows.SockaddrInet4).Port
}

func TestWindowsStreamAcceptReadinessAndShutdown(t *testing.T) {
	entry, port := openWindowsLoopbackSocket(t, windows.SOCK_STREAM)
	if entry.socketType != filetypeSocketStream || entry.rights&rightSockAccept == 0 {
		t.Fatalf("stream descriptor has type %d and rights %#x", entry.socketType, entry.rights)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	remote := netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), uint16(port))
	client, err := socketnet.DialTCP(ctx, netip.AddrPort{}, remote)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	deadline, _ := ctx.Deadline()
	if err := client.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := entry.socket.poll(1).Wait(ctx); err != nil {
		t.Fatal(err)
	}
	peer, err := socketAccept(ctx, entry)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.closeFile()
	if peer.socketType != filetypeSocketStream || peer.rights&rightSockAccept != 0 {
		t.Fatalf("accepted descriptor has type %d and rights %#x", peer.socketType, peer.rights)
	}
	if _, err := client.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	var request [4]byte
	n, flags, err := socketRecv(ctx, peer, [][]byte{request[:2], request[2:]}, socketWaitAll)
	if n != len(request) || flags != 0 || err != nil || string(request[:]) != "ping" {
		t.Fatalf("receive = %q, %d bytes, flags %d, error %v", request, n, flags, err)
	}
	n, err = socketSend(ctx, peer, [][]byte{[]byte("po"), []byte("ng")})
	if n != 4 || err != nil {
		t.Fatalf("send = %d bytes, error %v", n, err)
	}
	if err := socketShutdown(peer, 2); err != nil {
		t.Fatal(err)
	}
	reply, err := io.ReadAll(client)
	if err != nil || string(reply) != "pong" {
		t.Fatalf("reply = %q, error %v", reply, err)
	}
}

func TestWindowsDatagramPeekAndTruncation(t *testing.T) {
	entry, port := openWindowsLoopbackSocket(t, windows.SOCK_DGRAM)
	address := &windows.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}, Port: port}
	sender, err := windows.Socket(windows.AF_INET, windows.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.Closesocket(sender)
	if entry.socketType != filetypeSocketDgram {
		t.Fatalf("descriptor type = %d, want datagram socket", entry.socketType)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	send := func() {
		t.Helper()
		if err := windows.Sendto(sender, []byte("abcdef"), 0, address); err != nil {
			t.Fatal(err)
		}
	}
	read := func(buf []byte, max int, opts uint16, want string, wantFlags uint16) {
		t.Helper()
		clear(buf)
		n, flags, err := socketRecv(ctx, entry, [][]byte{buf[:2], buf[2:max]}, opts)
		if n != len(want) || flags != wantFlags || err != nil || string(buf[:len(want)]) != want {
			t.Fatalf("receive = %q, %d bytes, flags %d, error %v, want %q with flags %d",
				buf[:max], n, flags, err, want, wantFlags)
		}
	}
	var buf [6]byte
	send()
	read(buf[:], 3, socketPeek, "abc", socketTrunc)
	read(buf[:], 6, 0, "abcdef", 0)
	send()
	read(buf[:], 3, 0, "abc", socketTrunc)

	entry.flags = socketNonblock
	n, flags, err := socketRecv(ctx, entry, [][]byte{buf[:]}, 0)
	if n != 0 || flags != 0 || socketErrno(err) != wasiEAgain {
		t.Fatalf("empty queue = %d bytes, flags %d, error %v, want would-block", n, flags, err)
	}
}
