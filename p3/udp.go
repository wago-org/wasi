package p3

import (
	"bytes"
	"context"
	"net/netip"
	"sync"
	"time"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/socketnet"
	"github.com/wago-org/wasi/internal/wasiip"
)

type udpSocket struct {
	family      uint32
	mu          sync.Mutex
	read        sync.Mutex
	write       sync.Mutex
	conn        *socketnet.UDPConn
	local       netip.AddrPort
	peer        netip.AddrPort
	logicalPeer bool
	closed      bool
	hop         int
	readBuf     int
	sendBuf     int
}

func udpOptions(policy SocketPolicy, budget *socketBudget) []component.Option {
	table := &socketTable[udpSocket]{tag: udpResource, budget: budget}
	create := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		if policy == nil {
			return []component.Value{socketErr(socketDenied)}, nil
		}
		socket := &udpSocket{family: args[0].(uint32), readBuf: 64 << 10, sendBuf: 64 << 10}
		return []component.Value{table.add(socket)}, nil
	}
	closeSocket := func(_ context.Context, rep uint32) error {
		socket := table.remove(rep)
		if socket == nil {
			return nil
		}
		defer budget.release()
		socket.mu.Lock()
		defer socket.mu.Unlock()
		socket.closed = true
		if socket.conn != nil {
			_ = socket.conn.Close()
		}
		return nil
	}

	t := component.NewTypeTable()
	family := t.Enum("ipv4", "ipv6")
	code := socketErrorType(t)
	address := socketAddressType(t)
	void := component.TypeRef{}
	bytes := t.List(component.Prim("u8"))
	u64, u8 := component.Prim("u64"), component.Prim("u8")
	result := func(name string, args []component.TypeRef, returns component.TypeRef, async bool, fn udpMethod) component.Option {
		types := append([]component.TypeRef{t.Borrow(udpResource)}, args...)
		signature := t.Func(types, t.Result(returns, code))
		handler := func(ctx context.Context, args []component.Value) ([]component.Value, error) {
			socket := table.find(args[0])
			if socket == nil {
				return []component.Value{socketErr(socketInvalidState)}, nil
			}
			return []component.Value{fn(socket, ctx, args[1:])}, nil
		}
		name = "[method]udp-socket." + name
		if async {
			return asyncSocketImport(name, signature, t.Resolver(), handler)
		}
		return component.WithImportCustom(socketInterface, name, handler, signature, t.Resolver())
	}
	return []component.Option{
		component.WithResourcesHook(table.attach),
		component.WithResourceTag(socketInterface, "udp-socket", udpResource),
		component.WithHostResourceDtor(udpResource, closeSocket),
		importFunc(t, socketInterface, "[static]udp-socket.create", []component.TypeRef{family}, t.Result(t.Own(udpResource), code), create),
		importFunc(t, socketInterface, "[method]udp-socket.get-address-family", []component.TypeRef{t.Borrow(udpResource)}, family,
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				return []component.Value{table.find(args[0]).family}, nil
			}),
		result("bind", []component.TypeRef{address}, void, false, func(s *udpSocket, ctx context.Context, args []component.Value) component.ResultValue {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.bind(ctx, policy, wasiip.DecodeSocketAddress(args[0]))
		}),
		result("connect", []component.TypeRef{address}, void, false, func(s *udpSocket, ctx context.Context, args []component.Value) component.ResultValue {
			peer := wasiip.DecodeSocketAddress(args[0])
			if !s.read.TryLock() {
				return socketErr(socketInvalidState)
			}
			defer s.read.Unlock()
			if !s.write.TryLock() {
				return socketErr(socketInvalidState)
			}
			defer s.write.Unlock()
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.closed {
				return socketErr(socketInvalidState)
			}
			if !s.accepts(peer) || peer.Port() == 0 || peer.Addr().IsUnspecified() {
				return socketErr(socketInvalidArgument)
			}
			if !policy(ctx, UDPConnect, peer) {
				return socketErr(socketDenied)
			}
			if r := s.ensureBound(ctx, policy); r.IsErr {
				return r
			}
			return s.associate(peer)
		}),
		result("disconnect", nil, void, false, udpDisconnect),
		component.WithByteListArguments(result("send", []component.TypeRef{bytes, t.Option(address)}, void, true, udpSend(policy))),
		result("receive", nil, t.Tuple(bytes, address), true, udpReceive(policy)),
		result("get-local-address", nil, address, false, udpAddress(false)),
		result("get-remote-address", nil, address, false, udpAddress(true)),
		result("get-unicast-hop-limit", nil, u8, false, udpGetHop),
		result("set-unicast-hop-limit", []component.TypeRef{u8}, void, false, udpSetHop),
		result("get-receive-buffer-size", nil, u64, false, udpBuffer(true, false)),
		result("set-receive-buffer-size", []component.TypeRef{u64}, void, false, udpBuffer(true, true)),
		result("get-send-buffer-size", nil, u64, false, udpBuffer(false, false)),
		result("set-send-buffer-size", []component.TypeRef{u64}, void, false, udpBuffer(false, true)),
	}
}

type udpMethod func(*udpSocket, context.Context, []component.Value) component.ResultValue

func asyncSocketImport(name string, sig component.FuncDesc, resolve component.Resolver, fn component.HostFunc) component.Option {
	sig.Async = true
	return component.WithImportModes(socketInterface, name, fn, fn.Async(), sig, resolve)
}

func (s *udpSocket) accepts(a netip.AddrPort) bool {
	return socketAccepts(s.family, a)
}

// bind requires s.mu. It leaves the socket unbound if setup fails.
func (s *udpSocket) bind(ctx context.Context, policy SocketPolicy, addr netip.AddrPort) component.ResultValue {
	if s.closed || s.conn != nil {
		return socketErr(socketInvalidState)
	}
	if !s.accepts(addr) {
		return socketErr(socketInvalidArgument)
	}
	if !policy(ctx, UDPBind, addr) {
		return socketErr(socketDenied)
	}
	conn, err := socketnet.ListenUDP(addr)
	if err != nil {
		return socketIOError(err)
	}
	if err := s.configure(conn); err != nil {
		_ = conn.Close()
		return socketIOError(err)
	}
	s.conn = conn
	s.local = conn.LocalAddrPort()
	s.logicalPeer = socketnet.NeedsLogicalUDPPeer(addr)
	return socketOK(nil)
}

func (s *udpSocket) ensureBound(ctx context.Context, policy SocketPolicy) component.ResultValue {
	if s.conn != nil {
		return socketOK(nil)
	}
	addr := netip.IPv4Unspecified()
	if s.family == 1 {
		addr = netip.IPv6Unspecified()
	}
	return s.bind(ctx, policy, netip.AddrPortFrom(addr, 0))
}

func (s *udpSocket) configure(conn *socketnet.UDPConn) error {
	if err := conn.SetReadBuffer(s.readBuf); err != nil {
		return err
	}
	if err := conn.SetWriteBuffer(s.sendBuf); err != nil {
		return err
	}
	if s.hop == 0 {
		return nil
	}
	return conn.SetHopLimit(s.hop)
}

func udpDisconnect(s *udpSocket, _ context.Context, _ []component.Value) component.ResultValue {
	if !s.read.TryLock() {
		return socketErr(socketInvalidState)
	}
	defer s.read.Unlock()
	if !s.write.TryLock() {
		return socketErr(socketInvalidState)
	}
	defer s.write.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !s.peer.IsValid() {
		return socketErr(socketInvalidState)
	}
	return s.associate(netip.AddrPort{})
}

func (s *udpSocket) associate(peer netip.AddrPort) component.ResultValue {
	if s.logicalPeer {
		s.peer = peer
		return socketOK(nil)
	}
	local, err := s.conn.SetUDPPeer(peer)
	if err != nil {
		return socketIOError(err)
	}
	s.local, s.peer = local, peer
	return socketOK(nil)
}

func udpSend(policy SocketPolicy) udpMethod {
	return func(s *udpSocket, ctx context.Context, args []component.Value) component.ResultValue {
		maxSize := 65507 // maximum IPv4 payload without IP options
		if s.family == 1 {
			maxSize = 65527 // maximum IPv6 payload without extension headers
		}
		var data []byte
		switch value := args[0].(type) {
		case []byte:
			data = value
		case []component.Value:
			if len(value) > maxSize {
				return socketErr(socketDatagramTooLarge)
			}
			data = make([]byte, len(value))
			for i, item := range value {
				data[i] = byte(item.(uint32))
			}
		}
		if len(data) > maxSize {
			return socketErr(socketDatagramTooLarge)
		}
		if !s.write.TryLock() {
			return socketErr(socketInvalidState)
		}
		defer s.write.Unlock()
		s.mu.Lock()
		peer, conn, result := s.prepareSend(ctx, policy, args[1])
		kernelConnected := s.peer.IsValid() && !s.logicalPeer
		s.mu.Unlock()
		if result.IsErr {
			return result
		}
		stop, err := socketDeadline(ctx, conn.SetWriteDeadline)
		if err != nil {
			return socketIOError(err)
		}
		defer stop()
		if kernelConnected {
			_, err = conn.WriteUDP(data)
		} else {
			_, err = conn.WriteToUDPAddrPort(data, peer)
		}
		return socketIOError(err)
	}
}

func (s *udpSocket) prepareSend(ctx context.Context, policy SocketPolicy, requested component.Value) (netip.AddrPort, *socketnet.UDPConn, component.ResultValue) {
	peer := s.peer
	if requested != nil {
		peer = wasiip.DecodeSocketAddress(requested)
	}
	if s.closed {
		return peer, nil, socketErr(socketInvalidState)
	}
	if !s.accepts(peer) || peer.Port() == 0 || peer.Addr().IsUnspecified() || s.peer.IsValid() && s.peer != peer {
		return peer, nil, socketErr(socketInvalidArgument)
	}
	if !policy(ctx, UDPSend, peer) {
		return peer, nil, socketErr(socketDenied)
	}
	result := s.ensureBound(ctx, policy)
	return peer, s.conn, result
}

func udpReceive(policy SocketPolicy) udpMethod {
	return func(s *udpSocket, ctx context.Context, _ []component.Value) component.ResultValue {
		if !s.read.TryLock() {
			return socketErr(socketInvalidState)
		}
		defer s.read.Unlock()
		s.mu.Lock()
		conn, peer := s.conn, s.peer
		s.mu.Unlock()
		if conn == nil {
			return socketErr(socketInvalidState)
		}
		stop, err := socketDeadline(ctx, conn.SetReadDeadline)
		if err != nil {
			return socketIOError(err)
		}
		defer stop()
		buf := socketnet.TakeDatagramBuffer()
		defer socketnet.PutDatagramBuffer(buf)
		for ctx.Err() == nil {
			n, source, err := conn.ReadFromUDPAddrPort(buf[:])
			if err != nil {
				return socketIOError(err)
			}
			if !source.IsValid() && peer.IsValid() {
				source = peer
			}
			if (!peer.IsValid() || peer == source) && policy(ctx, UDPReceive, source) {
				return socketOK([]component.Value{bytes.Clone(buf[:n]), wasiip.EncodeSocketAddress(source)})
			}
		}
		return socketIOError(ctx.Err())
	}
}

// socketDeadline leaves the deadline clear before a later operation can use the
// same direction of this socket.
func socketDeadline(ctx context.Context, set func(time.Time) error) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	deadline, hasDeadline := ctx.Deadline()
	if hasDeadline {
		if err := set(deadline); err != nil {
			return nil, err
		}
	}
	if !hasDeadline && ctx.Done() == nil {
		return func() {}, nil
	}
	fired := make(chan struct{})
	cancel := context.AfterFunc(ctx, func() {
		_ = set(time.Now())
		close(fired)
	})
	if hasDeadline {
		return func() {
			if !cancel() {
				<-fired
			}
			_ = set(time.Time{})
		}, nil
	}
	return func() {
		if !cancel() {
			<-fired
			_ = set(time.Time{})
		}
	}, nil
}

func udpAddress(remote bool) udpMethod {
	return func(s *udpSocket, _ context.Context, _ []component.Value) component.ResultValue {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed || s.conn == nil || remote && !s.peer.IsValid() {
			return socketErr(socketInvalidState)
		}
		addr := s.peer
		if !remote {
			addr = s.local
		}
		return socketOK(wasiip.EncodeSocketAddress(addr))
	}
}

func udpBuffer(receive, set bool) udpMethod {
	return func(s *udpSocket, _ context.Context, args []component.Value) component.ResultValue {
		s.mu.Lock()
		defer s.mu.Unlock()
		buffer := &s.sendBuf
		if receive {
			buffer = &s.readBuf
		}
		if !set {
			return socketOK(uint64(*buffer))
		}
		size := args[0].(uint64)
		if size == 0 {
			return socketErr(socketInvalidArgument)
		}
		n := int(min(size, 16<<20))
		if s.conn != nil {
			var err error
			if receive {
				err = s.conn.SetReadBuffer(n)
			} else {
				err = s.conn.SetWriteBuffer(n)
			}
			if err != nil {
				return socketIOError(err)
			}
		}
		*buffer = n
		return socketOK(nil)
	}
}

func udpGetHop(s *udpSocket, _ context.Context, _ []component.Value) component.ResultValue {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hop != 0 {
		return socketOK(uint32(s.hop))
	}
	if s.conn == nil {
		return socketOK(uint32(64))
	}
	hops, err := s.conn.HopLimit()
	if err != nil {
		return socketIOError(err)
	}
	return socketOK(uint32(hops))
}

func udpSetHop(s *udpSocket, _ context.Context, args []component.Value) component.ResultValue {
	hop := int(args[0].(uint32))
	if hop == 0 {
		return socketErr(socketInvalidArgument)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != nil {
		if err := s.conn.SetHopLimit(hop); err != nil {
			return socketIOError(err)
		}
	}
	s.hop = hop
	return socketOK(nil)
}
