package p2

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"syscall"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/socketnet"
	"github.com/wago-org/wasi/internal/wasiip"
)

type SocketOperation = socketnet.SocketOperation
type SocketPolicy = socketnet.SocketPolicy

const (
	TCPBind    = socketnet.TCPBind
	TCPListen  = socketnet.TCPListen
	TCPAccept  = socketnet.TCPAccept
	TCPConnect = socketnet.TCPConnect
)

const (
	netUnknown uint32 = iota
	netDenied
	netUnsupported
	netInvalidArgument
	netOutOfMemory
	netTimeout
	netConcurrencyConflict
	netNotInProgress
	netWouldBlock
	netInvalidState
	netNewSocketLimit
	netAddressNotBindable
	netAddressInUse
	netRemoteUnreachable
	netConnectionRefused
	netConnectionReset
	netConnectionAborted
	netDatagramTooLarge
)

type tcpPhase uint8

const (
	tcpUnbound tcpPhase = iota
	tcpBinding
	tcpBound
	tcpConnecting
	tcpConnected
	tcpStartingListen
	tcpListening
	tcpClosed
)

type tcpState struct {
	mu       sync.Mutex
	phase    tcpPhase
	ipv6     bool
	binding  *socketnet.TCPBinding
	conn     *socketnet.TCPConn
	listener *socketnet.TCPListener
	backlog  uint64
	pending  *tcpPending
}

type tcpPending struct {
	done   chan struct{}
	cancel context.CancelFunc
	conn   *socketnet.TCPConn
	err    error
}

func tryTCPMethod(policy SocketPolicy, s *hostState, fs *filesystemState) (component.HostFunc, map[string]component.HostFunc, component.Option) {
	var sockets = map[uint32]*tcpState{}
	var sequence uint32
	store := func(socket *tcpState) (uint32, bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.networks >= s.limits.MaxNetworkHandles || sequence == ^uint32(0) {
			return 0, false
		}
		rep := sequence + 1
		handle, err := s.resources.TryNewOwn(tcpSocketResource, rep)
		if err != nil {
			return 0, false
		}
		sequence = rep
		s.networks++
		sockets[rep] = socket
		return handle, true
	}
	create := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		handle, ok := store(&tcpState{ipv6: args[0].(uint32) == 1})
		if !ok {
			return socketFailure(netNewSocketLimit), nil
		}
		return socketSuccess(handle), nil
	}
	drop := component.WithHostResourceDtor(tcpSocketResource, func(_ context.Context, rep uint32) error {
		s.mu.Lock()
		socket := sockets[rep]
		if socket != nil {
			delete(sockets, rep)
			s.networks--
		}
		s.mu.Unlock()
		if socket != nil {
			socket.close()
		}
		return nil
	})

	method := func(fn func(context.Context, *tcpState, []component.Value) ([]component.Value, error)) component.HostFunc {
		return func(ctx context.Context, args []component.Value) ([]component.Value, error) {
			s.mu.Lock()
			socket := sockets[args[0].(uint32)]
			s.mu.Unlock()
			if socket == nil {
				return socketFailure(netInvalidState), nil
			}
			socket.mu.Lock()
			defer socket.mu.Unlock()
			return fn(ctx, socket, args[1:])
		}
	}
	methods := map[string]component.HostFunc{
		"start-bind": method(func(ctx context.Context, socket *tcpState, args []component.Value) ([]component.Value, error) {
			if socket.phase != tcpUnbound {
				return socketFailure(netInvalidState), nil
			}
			addr := wasiip.DecodeSocketAddress(args[1])
			if !socketnet.ValidTCPAddress(socket.ipv6, addr, false) {
				return socketFailure(netInvalidArgument), nil
			}
			if !policy(ctx, TCPBind, addr) {
				return socketFailure(netDenied), nil
			}
			if err := socket.bind(addr); err != nil {
				return socketFailure(tcpError(err)), nil
			}
			socket.phase = tcpBinding
			return socketSuccess(nil), nil
		}),
		"finish-bind": method(finishTCPPhase(tcpBinding, tcpBound)),
		"start-listen": method(func(ctx context.Context, socket *tcpState, _ []component.Value) ([]component.Value, error) {
			if socket.phase != tcpBound {
				return socketFailure(netInvalidState), nil
			}
			if !policy(ctx, TCPListen, socket.binding.LocalAddrPort()) {
				return socketFailure(netDenied), nil
			}
			listener, err := socket.binding.Listen(socket.backlog)
			if err != nil {
				if !socket.binding.LocalAddrPort().IsValid() {
					socket.binding = nil
					socket.phase = tcpClosed
				}
				return socketFailure(tcpError(err)), nil
			}
			socket.binding = nil
			socket.listener = listener
			socket.phase = tcpStartingListen
			return socketSuccess(nil), nil
		}),
		"finish-listen": method(finishTCPPhase(tcpStartingListen, tcpListening)),
		"start-connect": method(func(ctx context.Context, socket *tcpState, args []component.Value) ([]component.Value, error) {
			if socket.phase != tcpUnbound && socket.phase != tcpBound {
				return socketFailure(netInvalidState), nil
			}
			addr := wasiip.DecodeSocketAddress(args[1])
			if !socketnet.ValidTCPAddress(socket.ipv6, addr, true) {
				return socketFailure(netInvalidArgument), nil
			}
			if !policy(ctx, TCPConnect, addr) {
				return socketFailure(netDenied), nil
			}
			binding := socket.binding
			socket.binding = nil
			socket.phase = tcpConnecting
			socket.startIO(ctx, func(ctx context.Context) (*socketnet.TCPConn, error) {
				if binding != nil {
					return binding.Connect(ctx, addr)
				}
				return socketnet.DialTCP(ctx, netip.AddrPort{}, addr)
			})
			return socketSuccess(nil), nil
		}),
		"finish-connect": method(func(_ context.Context, socket *tcpState, _ []component.Value) ([]component.Value, error) {
			if socket.phase != tcpConnecting {
				return socketFailure(netNotInProgress), nil
			}
			if !socket.pending.ready() {
				return socketFailure(netWouldBlock), nil
			}
			conn, err := socket.takeIO()
			if err != nil {
				socket.phase = tcpClosed
				return socketFailure(tcpError(err)), nil
			}
			streams, ok := fs.addSocketStreams(conn)
			if !ok {
				socket.phase = tcpClosed
				_ = conn.Close()
				return socketFailure(netOutOfMemory), nil
			}
			socket.conn = conn
			socket.phase = tcpConnected
			return socketSuccess(streams), nil
		}),
		"accept": method(func(ctx context.Context, socket *tcpState, _ []component.Value) ([]component.Value, error) {
			if socket.phase != tcpListening {
				return socketFailure(netInvalidState), nil
			}
			socket.startAccept(ctx, policy)
			if !socket.pending.ready() {
				return socketFailure(netWouldBlock), nil
			}
			conn, err := socket.takeIO()
			if err != nil {
				return socketFailure(tcpError(err)), nil
			}
			client := &tcpState{phase: tcpConnected, conn: conn, ipv6: socket.ipv6}
			handle, ok := store(client)
			if !ok {
				_ = conn.Close()
				return socketFailure(netNewSocketLimit), nil
			}
			streams, ok := fs.addSocketStreams(conn)
			if !ok {
				rep, _ := s.resources.DropOwned(handle)
				s.mu.Lock()
				delete(sockets, rep)
				s.networks--
				s.mu.Unlock()
				_ = conn.Close()
				return socketFailure(netOutOfMemory), nil
			}
			return socketSuccess(append([]component.Value{handle}, streams...)), nil
		}),
		"local-address":  method(tcpAddress(false)),
		"remote-address": method(tcpAddress(true)),
		"is-listening": method(func(_ context.Context, socket *tcpState, _ []component.Value) ([]component.Value, error) {
			return []component.Value{socket.phase == tcpListening}, nil
		}),
		"address-family": method(func(_ context.Context, socket *tcpState, _ []component.Value) ([]component.Value, error) {
			family := uint32(0)
			if socket.ipv6 {
				family = 1
			}
			return []component.Value{family}, nil
		}),
		"subscribe": method(func(ctx context.Context, socket *tcpState, _ []component.Value) ([]component.Value, error) {
			probe := pollableValue{
				ready: func() bool {
					pending := socket.pollOperation(ctx, policy)
					return pending == nil || pending.ready()
				},
				wait: func(ctx context.Context) error {
					if pending := socket.pollOperation(ctx, policy); pending != nil {
						return pending.wait(ctx)
					}
					return nil
				},
			}
			rep, err := s.addPollable(probe)
			if err != nil {
				return nil, err
			}
			return []component.Value{rep}, nil
		}),
		"set-listen-backlog-size": method(func(_ context.Context, socket *tcpState, args []component.Value) ([]component.Value, error) {
			value := args[0].(uint64)
			if value == 0 {
				return socketFailure(netInvalidArgument), nil
			}
			switch socket.phase {
			case tcpUnbound, tcpBinding, tcpBound:
				socket.backlog = value
			case tcpStartingListen, tcpListening:
				if err := socket.listener.SetBacklog(value); err != nil {
					return socketFailure(tcpError(err)), nil
				}
			default:
				return socketFailure(netInvalidState), nil
			}
			return socketSuccess(nil), nil
		}),
		"shutdown": method(func(_ context.Context, socket *tcpState, args []component.Value) ([]component.Value, error) {
			if socket.phase != tcpConnected {
				return socketFailure(netInvalidState), nil
			}
			direction := args[0].(uint32)
			var err error
			if direction != 1 {
				err = socket.conn.CloseRead()
			}
			if direction != 0 {
				err = errors.Join(err, socket.conn.CloseWrite())
			}
			if err != nil {
				return socketFailure(tcpError(err)), nil
			}
			return socketSuccess(nil), nil
		}),
	}
	for _, option := range wasiip.TCPOptions {
		methods[option.Name] = method(func(_ context.Context, socket *tcpState, _ []component.Value) ([]component.Value, error) {
			target, err := socket.optionSocket()
			if err != nil {
				return socketFailure(tcpError(err)), nil
			}
			raw, err := target.GetTCPOption(option.ID, socket.ipv6)
			if err != nil {
				return socketFailure(tcpError(err)), nil
			}
			return socketSuccess(option.Value(raw)), nil
		})
		methods["set-"+option.Name] = method(func(_ context.Context, socket *tcpState, args []component.Value) ([]component.Value, error) {
			value := wasiip.TCPOptionValue(args[0])
			if value == 0 && option.ID != socketnet.KeepAlive {
				return socketFailure(netInvalidArgument), nil
			}
			target, err := socket.optionSocket()
			if err == nil {
				err = target.SetTCPOption(option.ID, socket.ipv6, value)
			}
			if err != nil {
				return socketFailure(tcpError(err)), nil
			}
			return socketSuccess(nil), nil
		})
	}
	return create, methods, drop
}

func (s *tcpState) bind(addr netip.AddrPort) error {
	if s.binding != nil {
		return s.binding.Bind(addr)
	}
	binding, err := socketnet.BindTCP(addr)
	if err == nil {
		s.binding = binding
	}
	return err
}

func (s *tcpState) optionSocket() (socketnet.TCPOptions, error) {
	switch {
	case s.conn != nil:
		return s.conn, nil
	case s.listener != nil:
		return s.listener, nil
	case s.phase == tcpConnecting || s.phase == tcpClosed:
		return nil, net.ErrClosed
	case s.binding != nil:
		return s.binding, nil
	default:
		binding, err := socketnet.OpenTCP(s.ipv6)
		if err != nil {
			return nil, err
		}
		s.binding = binding
		return binding, nil
	}
}

func (s *tcpState) startIO(ctx context.Context, op func(context.Context) (*socketnet.TCPConn, error)) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	pending := &tcpPending{done: make(chan struct{}), cancel: cancel}
	s.pending = pending
	go func() {
		defer close(pending.done)
		defer cancel()
		conn, err := op(ctx)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.phase == tcpClosed && conn != nil {
			_ = conn.Close()
			conn = nil
		}
		pending.conn, pending.err = conn, err
	}()
}

func (s *tcpState) startAccept(ctx context.Context, policy SocketPolicy) {
	if s.pending != nil {
		return
	}
	listener := s.listener
	s.startIO(ctx, func(ctx context.Context) (*socketnet.TCPConn, error) {
		for ctx.Err() == nil {
			conn, err := listener.AcceptTCPRetrying(ctx)
			if err != nil {
				return nil, err
			}
			if policy(ctx, TCPAccept, conn.RemoteAddrPort()) {
				return conn, nil
			}
			_ = conn.Close()
		}
		return nil, ctx.Err()
	})
}

func (s *tcpState) pollOperation(ctx context.Context, policy SocketPolicy) *tcpPending {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase == tcpListening {
		s.startAccept(ctx, policy)
	}
	return s.pending
}

func (s *tcpState) takeIO() (*socketnet.TCPConn, error) {
	pending := s.pending
	s.pending = nil
	return pending.conn, pending.err
}

func (s *tcpState) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase = tcpClosed
	if s.pending != nil {
		s.pending.cancel()
		if s.pending.conn != nil {
			_ = s.pending.conn.Close()
		}
	}
	if s.listener != nil {
		_ = s.listener.Close()
	}
	if s.binding != nil {
		_ = s.binding.Close()
	}
	if s.conn != nil {
		_ = s.conn.Close()
	}
}

func (p *tcpPending) ready() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *tcpPending) wait(ctx context.Context) error {
	select {
	case <-p.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func finishTCPPhase(from, to tcpPhase) func(context.Context, *tcpState, []component.Value) ([]component.Value, error) {
	return func(_ context.Context, socket *tcpState, _ []component.Value) ([]component.Value, error) {
		if socket.phase != from {
			return socketFailure(netNotInProgress), nil
		}
		socket.phase = to
		return socketSuccess(nil), nil
	}
}

func tcpAddress(remote bool) func(context.Context, *tcpState, []component.Value) ([]component.Value, error) {
	return func(_ context.Context, socket *tcpState, _ []component.Value) ([]component.Value, error) {
		var addr netip.AddrPort
		switch {
		case socket.conn != nil:
			addr = socket.conn.LocalAddrPort()
			if remote {
				addr = socket.conn.RemoteAddrPort()
			}
		case !remote && socket.listener != nil:
			addr = socket.listener.LocalAddrPort()
		case !remote && socket.binding != nil && socket.binding.LocalAddrPort().IsValid():
			addr = socket.binding.LocalAddrPort()
		default:
			return socketFailure(netInvalidState), nil
		}
		return socketSuccess(wasiip.EncodeSocketAddress(addr)), nil
	}
}

func socketSuccess(value component.Value) []component.Value {
	return []component.Value{component.ResultValue{Payload: value}}
}

func tcpError(err error) uint32 {
	var netErr net.Error
	switch {
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
		return netDenied
	case errors.Is(err, syscall.ENOSYS), errors.Is(err, syscall.ENOTSUP), errors.Is(err, syscall.ENOPROTOOPT):
		return netUnsupported
	case errors.Is(err, syscall.EINVAL), errors.Is(err, syscall.EAFNOSUPPORT):
		return netInvalidArgument
	case errors.Is(err, syscall.ENOMEM), errors.Is(err, syscall.ENOBUFS):
		return netOutOfMemory
	case errors.Is(err, syscall.EMFILE), errors.Is(err, syscall.ENFILE):
		return netNewSocketLimit
	case errors.Is(err, syscall.EADDRNOTAVAIL):
		return netAddressNotBindable
	case errors.Is(err, syscall.EADDRINUSE):
		return netAddressInUse
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH):
		return netRemoteUnreachable
	case errors.Is(err, syscall.ECONNREFUSED):
		return netConnectionRefused
	case errors.Is(err, syscall.ECONNRESET):
		return netConnectionReset
	case errors.Is(err, syscall.ECONNABORTED):
		return netConnectionAborted
	case errors.Is(err, syscall.EMSGSIZE):
		return netDatagramTooLarge
	case errors.Is(err, syscall.EAGAIN):
		return netWouldBlock
	case errors.Is(err, net.ErrClosed), errors.Is(err, syscall.ENOTCONN):
		return netInvalidState
	case errors.Is(err, syscall.ETIMEDOUT), errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return netTimeout
	default:
		return netUnknown
	}
}
