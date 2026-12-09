package p3

import (
	"context"
	_ "embed"
	"net/netip"
	"runtime"
	"syscall"
	"testing"
	"time"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/wasiip"
)

//go:embed testdata/clock.wasm
var socketTableTestComponent []byte

func TestSocketDeadlineCleanup(t *testing.T) {
	for _, mode := range []string{"background", "finished", "cancelled", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			var cancel context.CancelFunc
			switch mode {
			case "finished", "cancelled":
				ctx, cancel = context.WithCancel(ctx)
			case "deadline":
				ctx, cancel = context.WithTimeout(ctx, time.Hour)
			}
			if cancel != nil {
				defer cancel()
			}
			var deadlines []time.Time
			fired := make(chan struct{})
			stop, err := socketDeadline(ctx, func(deadline time.Time) error {
				deadlines = append(deadlines, deadline)
				if mode == "cancelled" && !deadline.IsZero() {
					close(fired)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if mode == "cancelled" {
				// Wait for the cancellation deadline to be installed before
				// cleanup, so the test exercises the running callback path.
				cancel()
				select {
				case <-fired:
				case <-time.After(5 * time.Second):
					t.Fatal("cancellation did not install a deadline")
				}
			}
			stop()
			if mode == "cancelled" || mode == "deadline" {
				if len(deadlines) != 2 || deadlines[0].IsZero() || !deadlines[1].IsZero() {
					t.Fatalf("deadline updates = %v, want set then clear", deadlines)
				}
			} else if len(deadlines) != 0 {
				t.Fatalf("deadline updates = %v, want none", deadlines)
			}
		})
	}
}

func TestImplicitTCPListenPolicySeesAssignedPort(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("requires a native TCP binding")
	}
	var listenAddress netip.AddrPort
	policy := func(_ context.Context, operation SocketOperation, addr netip.AddrPort) bool {
		switch operation {
		case TCPBind:
			return true
		case TCPListen:
			listenAddress = addr
		}
		return false
	}
	socket := &tcpSocket{refs: 1}
	listener, result := socket.listen(context.Background(), policy)
	if listener != nil {
		_ = listener.Close()
		t.Fatal("opened a listener despite policy denial")
	}
	if result != socketErr(socketDenied) || listenAddress.Port() == 0 || socket.binding != nil {
		t.Fatalf("implicit listen returned %+v at %v with binding %v", result, listenAddress, socket.binding)
	}
}

func TestTCPReleaseCancelsPendingConnect(t *testing.T) {
	budget := &socketBudget{limit: 1}
	if !budget.reserve() {
		t.Fatal("could not reserve socket")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	socket := &tcpSocket{budget: budget, refs: 2, connectCancel: cancel}
	socket.release()
	if ctx.Err() != nil || budget.active.Load() != 1 {
		t.Fatal("releasing a shared reference canceled the connection")
	}
	socket.release()
	if ctx.Err() != context.Canceled || budget.active.Load() != 1 {
		t.Fatal("the canceled connection must retain its reservation until it finishes")
	}
	if got := socket.finishConnect(nil, ctx.Err()); got != socketErr(socketInvalidState) || budget.active.Load() != 0 {
		t.Fatalf("finishing the canceled connection returned %+v with %d reservations", got, budget.active.Load())
	}
}

func TestTCPNativeErrorCodes(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code uint32
	}{
		{syscall.ENOPROTOOPT, socketUnsupported},
		{syscall.ENOTCONN, socketInvalidState},
		{syscall.ETIMEDOUT, socketTimeout},
		{syscall.EPIPE, socketConnectionBroken},
	} {
		if got := socketIOError(tc.err); got != socketErr(tc.code) {
			t.Errorf("socket error %v = %+v, want case %d", tc.err, got, tc.code)
		}
	}
}

func TestSocketTableReleasesBudgetOnHandleLimit(t *testing.T) {
	ctx := context.Background()
	rt, err := newTestComponentRuntime(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	err = WithInstance(ctx, rt, socketTableTestComponent, Config{}, func(in *component.Instance) error {
		resources := in.Resources()
		if err := resources.SetLimit(1); err != nil {
			return err
		}
		budget := &socketBudget{limit: 2}
		table := socketTable[tcpSocket]{tag: tcpResource, resources: resources, budget: budget}
		if _, _, ok := table.addHandle(&tcpSocket{}); !ok {
			t.Fatal("first socket did not obtain a handle")
		}
		got := table.add(&tcpSocket{})
		if !got.IsErr || got.Payload != (component.VariantValue{Disc: socketOutOfMemory}) {
			t.Fatalf("creating socket with a full component table returned %+v", got)
		}
		if active := budget.active.Load(); active != 1 || len(table.sockets) != 1 {
			t.Fatalf("failed handle allocation left %d reservations and %d socket entries", active, len(table.sockets))
		}
		if err := resources.SetLimit(2); err != nil {
			return err
		}
		if got := table.add(&tcpSocket{}); got.IsErr {
			t.Fatalf("socket creation still failed after increasing the handle limit: %+v", got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

//go:embed testdata/lookup.wasm
var lookupBudgetComponent []byte

func TestLookupSharesNetworkBudget(t *testing.T) {
	ctx := context.Background()
	rt, err := newTestComponentRuntime(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	budget := &socketBudget{limit: 1}
	calls := 0
	resolve := func(context.Context, string) ([]netip.Addr, error) {
		calls++
		return []netip.Addr{netip.MustParseAddr("192.0.2.9")}, nil
	}
	err = rt.WithInstance(ctx, lookupBudgetComponent, func(in *component.Instance) error {
		if !budget.reserve() {
			t.Fatal("could not reserve the only network slot")
		}
		got, err := in.Call(ctx, "resolve-addresses", "example.test")
		if err != nil {
			return err
		}
		if len(got) != 1 || got[0] != lookupFailure(wasiip.TemporaryFailure) || calls != 0 {
			t.Fatalf("lookup with a full budget = %v, resolver calls = %d", got, calls)
		}
		budget.release()
		got, err = in.Call(ctx, "resolve-addresses", "example.test")
		if err != nil {
			return err
		}
		if len(got) != 1 || got[0].(component.ResultValue).IsErr || calls != 1 || budget.active.Load() != 0 {
			t.Fatalf("lookup with a free slot = %v, resolver calls = %d, reserved slots = %d", got, calls, budget.active.Load())
		}
		return nil
	}, lookupOption(resolve, budget))
	if err != nil {
		t.Fatal(err)
	}
}
