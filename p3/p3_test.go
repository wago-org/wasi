package p3_test

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi"
	"github.com/wago-org/wasi/internal/socketnet"
	"github.com/wago-org/wasi/p3"
)

//go:embed testdata/clock.wasm
var clockCommand []byte

func TestRunWaitsForMonotonicClock(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rt, err := component.NewRuntime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	random := bytes.NewReader(make([]byte, 8))
	if err := p3.Run(ctx, rt, clockCommand, p3.Config{Random: random}); err != nil {
		t.Fatal(err)
	}
	if random.Len() != 0 {
		t.Fatal("random import did not read eight bytes")
	}
}

func TestRunPropagatesRandomSourceFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rt, err := component.NewRuntime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	cause := errors.New("random source failed")
	err = p3.Run(ctx, rt, clockCommand, p3.Config{Random: failingReader{cause}})
	if !errors.Is(err, cause) {
		t.Fatalf("Run = %v, want %v", err, cause)
	}
}

type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }

//go:embed testdata/clock-stackful.wasm
var stackfulClockCommand []byte

func TestRunStackfulCommand(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rt, err := component.NewRuntime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if err := p3.Run(ctx, rt, stackfulClockCommand, p3.Config{}); err != nil {
		t.Fatal(err)
	}
}

//go:embed testdata/stdio.wasm
var stdioCommand []byte

func TestRunStreamsStdinToStdout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rt, err := component.NewRuntime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	input := bytes.Repeat([]byte("hello via streams\n"), 10000)
	for _, tc := range []struct {
		name   string
		limits p3.Limits
	}{
		{name: "default"},
		{name: "small-buffer", limits: p3.Limits{MaxStreams: 2, MaxAggregateBufferBytes: 512}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			cfg := p3.Config{Stdin: bytes.NewReader(input), Stdout: &out, Limits: tc.limits}
			if err := p3.Run(ctx, rt, stdioCommand, cfg); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(out.Bytes(), input) {
				t.Fatalf("stdout = %d bytes, want %d bytes with identical contents", out.Len(), len(input))
			}
		})
	}
}

//go:embed testdata/preopens.wasm
var preopenCommand []byte

func TestRunUsesConfiguredPreopen(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	host := t.TempDir()
	cfg := wasi.CommandConfig{Mounts: []wasi.Preopen{{
		GuestPath: "/data",
		HostPath:  host,
		Read:      true,
	}}}
	if err := wasi.Run(ctx, preopenCommand, cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Mounts[0].HostPath = filepath.Join(host, "missing")
	if err := wasi.Run(ctx, preopenCommand, cfg); err == nil {
		t.Fatal("missing host directory accepted")
	}
}

//go:embed testdata/filesystem.wasm
var filesystemCommand []byte

func TestRunCopiesFileThroughStreams(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	host := t.TempDir()
	input := bytes.Repeat([]byte("file stream\n"), 12000)
	if err := os.WriteFile(filepath.Join(host, "input.txt"), input, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := wasi.CommandConfig{Mounts: []wasi.Preopen{{
		GuestPath: "/data", HostPath: host, Read: true, Write: true, MutateDirectory: true,
	}}}
	if err := wasi.Run(ctx, filesystemCommand, cfg); err != nil {
		t.Fatal(err)
	}
	output, err := os.ReadFile(filepath.Join(host, "output.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want := append(make([]byte, 4), input[7:]...)
	if !bytes.Equal(output, want) {
		t.Fatalf("output file contains %d bytes, want %d matching bytes", len(output), len(want))
	}
}

//go:embed testdata/directory.wasm
var directoryCommand []byte

func TestRunReadsDirectoryEntries(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	host := t.TempDir()
	if err := os.WriteFile(filepath.Join(host, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := wasi.Run(ctx, directoryCommand, wasi.CommandConfig{Mounts: []wasi.Preopen{{
		GuestPath: "/data", HostPath: host, Read: true,
	}}})
	if err != nil {
		t.Fatal(err)
	}
}

//go:embed testdata/lookup.wasm
var lookupCommand []byte

func TestRunUsesExplicitNameResolver(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rt, err := component.NewRuntime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if err := p3.Run(ctx, rt, lookupCommand, p3.Config{}); err != nil {
		t.Fatalf("default lookup denial: %v", err)
	}
	names := make(chan string, 1)
	cfg := p3.Config{LookupIP: func(ctx context.Context, name string) ([]netip.Addr, error) {
		names <- name
		timer := time.NewTimer(20 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			return []netip.Addr{netip.MustParseAddr("::ffff:192.0.2.9"), netip.MustParseAddr("2001:db8::1")}, nil
		}
	}}
	if err := p3.Run(ctx, rt, lookupCommand, cfg); err != nil {
		t.Fatal(err)
	}
	select {
	case name := <-names:
		if name != "xn--mnchen-3ya.example" {
			t.Fatalf("resolver received %q", name)
		}
	default:
		t.Fatal("resolver was not called")
	}
}

//go:embed testdata/udp.wasm
var udpComponent []byte

func TestComponentSendsAndReceivesUDPWithPolicy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rt, err := component.NewRuntime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	exercise := func(config p3.Config, port uint16, want uint32) {
		t.Helper()
		err := p3.WithInstance(ctx, rt, udpComponent, config, func(in *component.Instance) error {
			got, err := in.Invoke(ctx, "exercise", uint32(port))
			if err == nil && (len(got) != 1 || got[0] != want) {
				t.Errorf("exercise returned %v, want %d", got, want)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	exercise(p3.Config{}, 1, 1)
	exercise(p3.Config{SocketPolicy: func(context.Context, p3.SocketOperation, netip.AddrPort) bool {
		return false
	}}, 1, 20)

	server, err := socketnet.ListenUDP(netip.MustParseAddrPort("127.0.0.1:0"))
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if deadline, ok := ctx.Deadline(); ok {
		if err := server.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
	}
	serverAddr := server.LocalAddrPort()
	replied := make(chan error, 1)
	go func() {
		var buf [4]byte
		n, peer, err := server.ReadFromUDPAddrPort(buf[:])
		if err == nil {
			if string(buf[:n]) != "ping" {
				err = errors.New("guest sent a datagram other than ping")
			} else {
				_, err = server.WriteToUDPAddrPort([]byte("pong"), peer)
			}
		}
		replied <- err
	}()
	config := p3.Config{SocketPolicy: func(_ context.Context, op p3.SocketOperation, addr netip.AddrPort) bool {
		switch op {
		case p3.UDPBind:
			return addr.Addr().IsUnspecified() && addr.Port() == 0
		case p3.UDPSend, p3.UDPReceive:
			return addr == serverAddr
		default:
			return false
		}
	}}
	exercise(config, serverAddr.Port(), 0)
	if err := <-replied; err != nil {
		t.Fatal(err)
	}
}

//go:embed testdata/tcp.wasm
var tcpComponent []byte

func TestComponentCopiesTCPAfterDroppingSocket(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rt, err := component.NewRuntime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	server, err := socketnet.ListenTCP(netip.MustParseAddrPort("127.0.0.1:0"))
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	serverAddr := server.LocalAddrPort()
	input := bytes.Repeat([]byte("TCP stream\n"), 12000)
	wrote := make(chan error, 1)
	go func() {
		conn, err := server.AcceptTCP()
		if err == nil {
			defer conn.Close()
			if deadline, ok := ctx.Deadline(); ok {
				err = conn.SetDeadline(deadline)
			}
			if err == nil {
				var received []byte
				received, err = io.ReadAll(conn)
				if err == nil && !bytes.Equal(received, input) {
					err = errors.New("TCP peer received unexpected data")
				}
			}
			if err == nil {
				_, err = conn.Write(input)
			}
		}
		wrote <- err
	}()
	var out bytes.Buffer
	config := p3.Config{
		Stdin:  bytes.NewReader(input),
		Stdout: &out,
		SocketPolicy: func(_ context.Context, op p3.SocketOperation, addr netip.AddrPort) bool {
			return op == p3.TCPConnect && addr == serverAddr
		},
	}
	err = p3.WithInstance(ctx, rt, tcpComponent, config, func(in *component.Instance) error {
		got, err := in.Invoke(ctx, "exercise", uint32(serverAddr.Port()))
		if err == nil && (len(got) != 1 || got[0] != uint32(0)) {
			t.Errorf("exercise returned %v, want [0]", got)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-wrote; err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), input) {
		t.Fatalf("stdout contains %d bytes, want %d matching bytes", out.Len(), len(input))
	}
}

//go:embed testdata/tcp-listen.wasm
var tcpListenerComponent []byte

func TestComponentAcceptsTCPAfterDroppingListener(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("requires native TCP bind support")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rt, err := component.NewRuntime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	addresses := make(chan netip.AddrPort, 1)
	loopback := netip.MustParseAddr("127.0.0.1")
	config := p3.Config{SocketPolicy: func(_ context.Context, op p3.SocketOperation, addr netip.AddrPort) bool {
		if addr.Addr() != loopback {
			return false
		}
		switch op {
		case p3.TCPBind:
			return true
		case p3.TCPListen:
			addresses <- addr
			return addr.Port() != 0
		case p3.TCPAccept:
			return true
		default:
			return false
		}
	}}
	dialed := make(chan error, 1)
	go func() {
		var addr netip.AddrPort
		select {
		case addr = <-addresses:
		case <-ctx.Done():
			dialed <- ctx.Err()
			return
		}
		for {
			conn, err := socketnet.DialTCP(ctx, netip.AddrPort{}, addr)
			if err == nil {
				dialed <- conn.Close()
				return
			}
			if ctx.Err() != nil {
				dialed <- err
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	err = p3.WithInstance(ctx, rt, tcpListenerComponent, config, func(in *component.Instance) error {
		got, err := in.Invoke(ctx, "exercise")
		if err == nil && (len(got) != 1 || got[0] != uint32(0)) {
			t.Errorf("exercise returned %v, want [0]", got)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if t.Failed() {
		return
	}
	if err := <-dialed; err != nil {
		t.Fatal(err)
	}
}
