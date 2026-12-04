package p3

import (
	"context"
	"errors"
	"math"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"syscall"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/socketnet"
)

// SocketOperation identifies the address capability requested by the guest.
type SocketOperation = socketnet.SocketOperation

const (
	UDPBind    = socketnet.UDPBind
	UDPConnect = socketnet.UDPConnect
	UDPSend    = socketnet.UDPSend
	UDPReceive = socketnet.UDPReceive
	TCPBind    = socketnet.TCPBind
	TCPListen  = socketnet.TCPListen
	TCPAccept  = socketnet.TCPAccept
	TCPConnect = socketnet.TCPConnect
)

// SocketPolicy grants socket operations to a guest by address.
type SocketPolicy = socketnet.SocketPolicy

const (
	socketDenied uint32 = iota
	socketUnsupported
	socketInvalidArgument
	socketOutOfMemory
	socketTimeout
	socketInvalidState
	socketAddressNotBindable
	socketAddressInUse
	socketRemoteUnreachable
	socketConnectionRefused
	socketConnectionBroken
	socketConnectionReset
	socketConnectionAborted
	socketDatagramTooLarge
	socketOther
)

const (
	socketInterface = "wasi:sockets/types" + version
	udpResource     = 0x030004
	tcpResource     = 0x030005
)

type socketBudget struct {
	limit  uint32
	active atomic.Uint32
}

func (b *socketBudget) reserve() bool {
	if b.active.Add(1) <= b.limit {
		return true
	}
	b.release()
	return false
}

func (b *socketBudget) release() { b.active.Add(^uint32(0)) }

type socketTable[T any] struct {
	mu        sync.RWMutex
	sockets   map[uint32]*T
	next      uint32
	tag       uint32
	resources *component.HandleTable
	budget    *socketBudget
}

func (t *socketTable[T]) add(socket *T) component.ResultValue {
	_, handle, ok := t.addHandle(socket)
	if !ok {
		return socketErr(socketOutOfMemory)
	}
	return socketOK(handle)
}

func (t *socketTable[T]) addHandle(socket *T) (rep, handle uint32, ok bool) {
	rep, ok = t.addRep(socket)
	if !ok {
		return 0, 0, false
	}
	handle, err := t.resources.TryNewOwn(t.tag, rep)
	if err != nil {
		t.remove(rep)
		t.budget.release()
		return 0, 0, false
	}
	return rep, handle, true
}

func (t *socketTable[T]) addRep(socket *T) (uint32, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.next == math.MaxUint32 || !t.budget.reserve() {
		return 0, false
	}
	if t.sockets == nil {
		t.sockets = make(map[uint32]*T)
	}
	t.next++
	t.sockets[t.next] = socket
	return t.next, true
}

func (t *socketTable[T]) find(value component.Value) *T {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.sockets[value.(uint32)]
}

func (t *socketTable[T]) remove(rep uint32) *T {
	t.mu.Lock()
	defer t.mu.Unlock()
	socket := t.sockets[rep]
	delete(t.sockets, rep)
	return socket
}

func (t *socketTable[T]) attach(resources *component.HandleTable) { t.resources = resources }

func socketAccepts(family uint32, address netip.AddrPort) bool {
	return socketnet.AcceptsAddress(family == 1, address)
}

func socketErrorType(t *component.TypeTable) component.TypeRef {
	return t.Variant(
		component.VariantCaseSpec{Name: "access-denied"},
		component.VariantCaseSpec{Name: "not-supported"},
		component.VariantCaseSpec{Name: "invalid-argument"},
		component.VariantCaseSpec{Name: "out-of-memory"},
		component.VariantCaseSpec{Name: "timeout"},
		component.VariantCaseSpec{Name: "invalid-state"},
		component.VariantCaseSpec{Name: "address-not-bindable"},
		component.VariantCaseSpec{Name: "address-in-use"},
		component.VariantCaseSpec{Name: "remote-unreachable"},
		component.VariantCaseSpec{Name: "connection-refused"},
		component.VariantCaseSpec{Name: "connection-broken"},
		component.VariantCaseSpec{Name: "connection-reset"},
		component.VariantCaseSpec{Name: "connection-aborted"},
		component.VariantCaseSpec{Name: "datagram-too-large"},
		component.VariantCaseSpec{Name: "other", Type: t.Option(component.Prim("string"))},
	)
}

func socketAddressType(t *component.TypeTable) component.TypeRef {
	u8, u16, u32 := component.Prim("u8"), component.Prim("u16"), component.Prim("u32")
	v4 := t.Tuple(u8, u8, u8, u8)
	v6 := t.Tuple(u16, u16, u16, u16, u16, u16, u16, u16)
	return t.Variant(
		component.VariantCaseSpec{Name: "ipv4", Type: t.Record("port", u16, "address", v4)},
		component.VariantCaseSpec{Name: "ipv6", Type: t.Record("port", u16, "flow-info", u32, "address", v6, "scope-id", u32)},
	)
}

func socketOK(value component.Value) component.ResultValue {
	return component.ResultValue{Payload: value}
}

func socketErr(code uint32) component.ResultValue {
	return component.ResultValue{IsErr: true, Payload: component.VariantValue{Disc: code}}
}

func socketIOError(err error) component.ResultValue {
	if err == nil {
		return socketOK(nil)
	}
	var netErr net.Error
	switch {
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
		return socketErr(socketDenied)
	case errors.Is(err, syscall.ENOSYS), errors.Is(err, syscall.ENOTSUP), errors.Is(err, syscall.ENOPROTOOPT):
		return socketErr(socketUnsupported)
	case errors.Is(err, syscall.ENOMEM), errors.Is(err, syscall.ENOBUFS):
		return socketErr(socketOutOfMemory)
	case errors.Is(err, syscall.EINVAL), errors.Is(err, syscall.EAFNOSUPPORT):
		return socketErr(socketInvalidArgument)
	case errors.Is(err, syscall.EADDRNOTAVAIL):
		return socketErr(socketAddressNotBindable)
	case errors.Is(err, syscall.EADDRINUSE):
		return socketErr(socketAddressInUse)
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH):
		return socketErr(socketRemoteUnreachable)
	case errors.Is(err, syscall.ECONNREFUSED):
		return socketErr(socketConnectionRefused)
	case errors.Is(err, syscall.ECONNRESET):
		return socketErr(socketConnectionReset)
	case errors.Is(err, syscall.ECONNABORTED):
		return socketErr(socketConnectionAborted)
	case errors.Is(err, syscall.EPIPE):
		return socketErr(socketConnectionBroken)
	case errors.Is(err, syscall.EMSGSIZE):
		return socketErr(socketDatagramTooLarge)
	case errors.Is(err, net.ErrClosed), errors.Is(err, syscall.ENOTCONN), errors.Is(err, context.Canceled):
		return socketErr(socketInvalidState)
	case errors.Is(err, syscall.ETIMEDOUT), errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return socketErr(socketTimeout)
	default:
		return socketErr(socketOther)
	}
}
