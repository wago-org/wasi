package p2

import (
	"bytes"
	"context"
	"fmt"
	"net/netip"
	"runtime"
	"sync"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/socketnet"
	"github.com/wago-org/wasi/internal/wasiip"
)

const (
	UDPBind    = socketnet.UDPBind
	UDPConnect = socketnet.UDPConnect
	UDPSend    = socketnet.UDPSend
	UDPReceive = socketnet.UDPReceive
)

type udpState struct {
	mu          sync.Mutex
	conn        *socketnet.UDPConn
	ipv6        bool
	bound       bool
	in, out     bool
	permit      uint64
	checked     bool
	local       netip.AddrPort
	peer        netip.AddrPort
	logicalPeer bool
	hop         uint32
	rcvBuf      uint64
	sndBuf      uint64
}

func udpHosts(s *hostState, policy SocketPolicy) (component.HostFunc, map[string]component.HostFunc, []component.Option) {
	sockets := map[uint32]*udpState{}
	incoming := map[uint32]*udpState{}
	outgoing := map[uint32]*udpState{}
	var next uint32

	create := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		if runtime.GOOS != "linux" && runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
			return socketFailure(netUnsupported), nil
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.networks >= s.limits.MaxNetworkHandles || next == ^uint32(0) {
			return socketFailure(netNewSocketLimit), nil
		}
		rep := next + 1
		handle, err := s.resources.TryNewOwn(udpSocketResource, rep)
		if err != nil {
			return socketFailure(netNewSocketLimit), nil
		}
		next = rep
		sockets[rep] = &udpState{ipv6: args[0].(uint32) == 1}
		s.networks++
		return socketSuccess(handle), nil
	}
	drop := func(resource uint32, table map[uint32]*udpState, dispose func(*udpState)) component.Option {
		return component.WithHostResourceDtor(resource, func(_ context.Context, rep uint32) error {
			s.mu.Lock()
			socket := table[rep]
			if socket != nil {
				delete(table, rep)
				s.networks--
			}
			s.mu.Unlock()
			if socket != nil {
				socket.mu.Lock()
				defer socket.mu.Unlock()
				dispose(socket)
			}
			return nil
		})
	}
	method := func(table map[uint32]*udpState, fn func(context.Context, *udpState, []component.Value) ([]component.Value, error)) component.HostFunc {
		return func(ctx context.Context, args []component.Value) ([]component.Value, error) {
			s.mu.Lock()
			socket := table[args[0].(uint32)]
			s.mu.Unlock()
			if socket == nil {
				return socketFailure(netInvalidState), nil
			}
			socket.mu.Lock()
			defer socket.mu.Unlock()
			return fn(ctx, socket, args[1:])
		}
	}
	subscribe := func(table map[uint32]*udpState, write, watch bool) component.HostFunc {
		return method(table, func(_ context.Context, socket *udpState, _ []component.Value) ([]component.Value, error) {
			// Socket subscriptions cover bind completion. Datagram stream
			// subscriptions cover readiness of the bound descriptor.
			probe := pollableValue{ready: func() bool { return true }, wait: func(context.Context) error { return nil }}
			if conn := socket.conn; watch && conn != nil {
				probe = pollableValue{ready: func() bool { return conn.DatagramReady(write) },
					wait: func(ctx context.Context) error { return conn.WaitDatagram(ctx, write) }}
			}
			rep, err := s.addPollable(probe)
			if err != nil {
				return nil, err
			}
			return []component.Value{rep}, nil
		})
	}
	methods := map[string]component.HostFunc{
		"start-bind": method(sockets, func(ctx context.Context, socket *udpState, args []component.Value) ([]component.Value, error) {
			if socket.conn != nil {
				return socketFailure(netInvalidState), nil
			}
			addr := wasiip.DecodeSocketAddress(args[1])
			if !socketnet.AcceptsAddress(socket.ipv6, addr) {
				return socketFailure(netInvalidArgument), nil
			}
			if !policy(ctx, UDPBind, addr) {
				return socketFailure(netDenied), nil
			}
			conn, err := socketnet.ListenUDP(addr)
			if err != nil {
				return socketFailure(tcpError(err)), nil
			}
			if err := socket.configure(conn); err != nil {
				_ = conn.Close()
				return socketFailure(tcpError(err)), nil
			}
			socket.conn = conn
			socket.local = conn.LocalAddrPort()
			socket.logicalPeer = socketnet.NeedsLogicalUDPPeer(addr)
			return socketSuccess(nil), nil
		}),
		"finish-bind": method(sockets, func(_ context.Context, socket *udpState, _ []component.Value) ([]component.Value, error) {
			if socket.conn == nil || socket.bound {
				return socketFailure(netNotInProgress), nil
			}
			socket.bound = true
			return socketSuccess(nil), nil
		}),
		"stream": method(sockets, func(ctx context.Context, socket *udpState, args []component.Value) ([]component.Value, error) {
			if !socket.bound {
				return socketFailure(netInvalidState), nil
			}
			if socket.in || socket.out {
				return socketFailure(netConcurrencyConflict), nil
			}
			var peer netip.AddrPort
			if args[0] != nil {
				peer = wasiip.DecodeSocketAddress(args[0])
				if !socket.acceptsPeer(peer) {
					return socketFailure(netInvalidArgument), nil
				}
				if !policy(ctx, UDPConnect, peer) {
					return socketFailure(netDenied), nil
				}
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.networks+2 > s.limits.MaxNetworkHandles || next > ^uint32(0)-2 {
				return socketFailure(netNewSocketLimit), nil
			}
			inputRep, outputRep := next+1, next+2
			input, output, ok := trySocketHandlePair(s.resources, incomingDatagramResource, outgoingDatagramResource, inputRep)
			if !ok {
				return socketFailure(netNewSocketLimit), nil
			}
			if peer != socket.peer && !socket.logicalPeer {
				local, err := socket.conn.SetUDPPeer(peer)
				if err != nil {
					_, _ = s.resources.TakeOwn(incomingDatagramResource, input)
					_, _ = s.resources.TakeOwn(outgoingDatagramResource, output)
					return socketFailure(tcpError(err)), nil
				}
				socket.local = local
			}
			socket.peer, socket.in, socket.out = peer, true, true
			incoming[inputRep] = socket
			outgoing[outputRep] = socket
			next = outputRep
			s.networks += 2
			return socketSuccess([]component.Value{input, output}), nil
		}),
		"local-address": method(sockets, func(_ context.Context, socket *udpState, _ []component.Value) ([]component.Value, error) {
			if socket.conn == nil {
				return socketFailure(netInvalidState), nil
			}
			return socketSuccess(wasiip.EncodeSocketAddress(socket.local)), nil
		}),
		"remote-address": method(sockets, func(_ context.Context, socket *udpState, _ []component.Value) ([]component.Value, error) {
			if !socket.peer.IsValid() {
				return socketFailure(netInvalidState), nil
			}
			return socketSuccess(wasiip.EncodeSocketAddress(socket.peer)), nil
		}),
		"address-family": method(sockets, func(_ context.Context, socket *udpState, _ []component.Value) ([]component.Value, error) {
			if socket.ipv6 {
				return []component.Value{uint32(1)}, nil
			}
			return []component.Value{uint32(0)}, nil
		}),
		"subscribe": subscribe(sockets, false, false),
		"receive": method(incoming, func(ctx context.Context, socket *udpState, args []component.Value) ([]component.Value, error) {
			if socket.conn == nil {
				return socketFailure(netInvalidState), nil
			}
			return socket.receive(ctx, policy, args[0].(uint64), int(min(s.limits.ioLimit(), 65535))), nil
		}),
		"incoming-subscribe": subscribe(incoming, false, true),
		"outgoing-subscribe": subscribe(outgoing, true, true),
		"check-send": method(outgoing, func(_ context.Context, socket *udpState, _ []component.Value) ([]component.Value, error) {
			if socket.conn == nil {
				return socketFailure(netInvalidState), nil
			}
			socket.checked, socket.permit = true, 0
			if socket.conn.DatagramReady(true) {
				socket.permit = 1
			}
			return socketSuccess(socket.permit), nil
		}),
		"send": method(outgoing, func(ctx context.Context, socket *udpState, args []component.Value) ([]component.Value, error) {
			if socket.conn == nil {
				return socketFailure(netInvalidState), nil
			}
			items := args[0].([]component.Value)
			if !socket.checked || uint64(len(items)) > socket.permit {
				return nil, fmt.Errorf("outgoing-datagram-stream.send exceeds check-send permit")
			}
			socket.checked, socket.permit = false, 0
			if len(items) == 0 {
				return socketSuccess(uint64(0)), nil
			}
			return socket.send(ctx, policy, items[0].([]component.Value)), nil
		}),
		"unicast-hop-limit": method(sockets, func(_ context.Context, socket *udpState, _ []component.Value) ([]component.Value, error) {
			if socket.conn != nil {
				value, err := socket.conn.HopLimit()
				if err != nil {
					return socketFailure(tcpError(err)), nil
				}
				return socketSuccess(uint32(value)), nil
			}
			if socket.hop != 0 {
				return socketSuccess(socket.hop), nil
			}
			return socketSuccess(uint32(64)), nil
		}),
		"set-unicast-hop-limit": method(sockets, func(_ context.Context, socket *udpState, args []component.Value) ([]component.Value, error) {
			value := args[0].(uint32)
			if value == 0 {
				return socketFailure(netInvalidArgument), nil
			}
			if socket.conn != nil {
				if err := socket.conn.SetHopLimit(int(value)); err != nil {
					return socketFailure(tcpError(err)), nil
				}
			}
			socket.hop = value
			return socketSuccess(nil), nil
		}),
	}
	for _, name := range []string{"receive", "send"} {
		write := name == "send"
		methods[name+"-buffer-size"] = method(sockets, udpBuffer(write, false))
		methods["set-"+name+"-buffer-size"] = method(sockets, udpBuffer(write, true))
	}

	return create, methods, []component.Option{
		drop(udpSocketResource, sockets, func(u *udpState) {
			if u.conn != nil {
				_ = u.conn.Close()
				u.conn = nil
			}
		}),
		drop(incomingDatagramResource, incoming, func(u *udpState) { u.in = false }),
		drop(outgoingDatagramResource, outgoing, func(u *udpState) {
			u.out, u.checked, u.permit = false, false, 0
		}),
	}
}

func (s *udpState) acceptsPeer(addr netip.AddrPort) bool {
	return socketnet.AcceptsAddress(s.ipv6, addr) && addr.Port() != 0 && !addr.Addr().IsUnspecified()
}

func (s *udpState) configure(conn *socketnet.UDPConn) error {
	if s.rcvBuf != 0 {
		if err := conn.SetReadBuffer(int(s.rcvBuf)); err != nil {
			return err
		}
	}
	if s.sndBuf != 0 {
		if err := conn.SetWriteBuffer(int(s.sndBuf)); err != nil {
			return err
		}
	}
	if s.hop != 0 {
		return conn.SetHopLimit(int(s.hop))
	}
	return nil
}

func udpBuffer(write, set bool) func(context.Context, *udpState, []component.Value) ([]component.Value, error) {
	return func(_ context.Context, socket *udpState, args []component.Value) ([]component.Value, error) {
		value := &socket.rcvBuf
		if write {
			value = &socket.sndBuf
		}
		if !set {
			if socket.conn != nil {
				size, err := socket.conn.BufferSize(write)
				if err != nil {
					return socketFailure(tcpError(err)), nil
				}
				return socketSuccess(uint64(size)), nil
			}
			if *value != 0 {
				return socketSuccess(*value), nil
			}
			return socketSuccess(uint64(64 << 10)), nil
		}
		n := min(args[0].(uint64), 1<<31-1)
		if n == 0 {
			return socketFailure(netInvalidArgument), nil
		}
		if socket.conn != nil {
			setSize := socket.conn.SetReadBuffer
			if write {
				setSize = socket.conn.SetWriteBuffer
			}
			if err := setSize(int(n)); err != nil {
				return socketFailure(tcpError(err)), nil
			}
		}
		*value = n
		return socketSuccess(nil), nil
	}
}

func (s *udpState) receive(ctx context.Context, policy SocketPolicy, count uint64, limit int) []component.Value {
	if count == 0 {
		return socketSuccess([]component.Value{})
	}
	buffer := socketnet.TakeDatagramBuffer()
	defer socketnet.PutDatagramBuffer(buffer)
	// A return may contain fewer than the requested datagrams. Bound work
	// here even when traffic from denied peers continuously reaches the host.
	for attempt := 0; attempt < 16 && ctx.Err() == nil; attempt++ {
		size, addr, err := s.conn.TryReceive(buffer[:])
		if err != nil {
			code := tcpError(err)
			if code == netWouldBlock {
				break
			}
			return socketFailure(code)
		}
		if !addr.IsValid() && s.peer.IsValid() {
			addr = s.peer
		}
		if (!s.peer.IsValid() || addr == s.peer) && policy(ctx, UDPReceive, addr) {
			if size > limit {
				return socketFailure(netDatagramTooLarge)
			}
			datagram := []component.Value{bytes.Clone(buffer[:size]), wasiip.EncodeSocketAddress(addr)}
			return socketSuccess([]component.Value{datagram})
		}
	}
	return socketSuccess([]component.Value{})
}

func (s *udpState) send(ctx context.Context, policy SocketPolicy, item []component.Value) []component.Value {
	addr := s.peer
	if item[1] != nil {
		addr = wasiip.DecodeSocketAddress(item[1])
	}
	if !s.acceptsPeer(addr) || (s.peer.IsValid() && addr != s.peer) {
		return socketFailure(netInvalidArgument)
	}
	if !policy(ctx, UDPSend, addr) {
		return socketFailure(netDenied)
	}
	buf, err := bytesValue(item[0])
	if err != nil || len(buf) > 65535 {
		return socketFailure(netDatagramTooLarge)
	}
	if s.peer.IsValid() && !s.logicalPeer {
		addr = netip.AddrPort{} // use the native connected destination
	}
	if err := s.conn.TrySend(buf, addr); err != nil {
		code := tcpError(err)
		if code == netWouldBlock {
			return socketSuccess(uint64(0))
		}
		return socketFailure(code)
	}
	return socketSuccess(uint64(1))
}
