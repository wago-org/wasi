package p3

import (
	"context"
	"errors"
	"net/netip"
	"sync"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/socketnet"
	"github.com/wago-org/wasi/internal/streamio"
	"github.com/wago-org/wasi/internal/wasiip"
)

type tcpSocket struct {
	budget        *socketBudget
	mu            sync.Mutex
	family        uint32
	refs          int
	dialed        bool
	connectCancel context.CancelFunc
	connection    *socketnet.TCPConn
	binding       *socketnet.TCPBinding
	listener      *socketnet.TCPListener
	backlog       uint64
	sent          bool
	received      bool
}

func tcpOptions(policy SocketPolicy, budget *socketBudget) []component.Option {
	table := &socketTable[tcpSocket]{tag: tcpResource, budget: budget}
	create := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		if policy == nil {
			return []component.Value{socketErr(socketDenied)}, nil
		}
		socket := &tcpSocket{budget: budget, family: args[0].(uint32), refs: 1}
		return []component.Value{table.add(socket)}, nil
	}
	closeSocket := func(_ context.Context, rep uint32) error {
		if socket := table.remove(rep); socket != nil {
			socket.release()
		}
		return nil
	}

	t := component.NewTypeTable()
	u8 := component.Prim("u8")
	code := socketErrorType(t)
	family := t.Enum("ipv4", "ipv6")
	address := socketAddressType(t)
	own, borrow := t.Own(tcpResource), t.Borrow(tcpResource)
	status := t.Result(component.TypeRef{}, code)
	future := t.Future(status)
	bytes := t.Stream(u8)
	ownedSockets := t.Stream(own)
	resolver := t.Resolver()
	newStatus := func(call component.HostCall) (*component.FutureWriter, component.Value, error) {
		if !call.CanPost() {
			return nil, nil, errors.New("wasi p3: TCP streams require an asynchronous export")
		}
		return call.Instance.NewFutureWithResolver(resolver(*status.TypeIndex), resolver)
	}
	resolve := func(writer *component.FutureWriter, result component.ResultValue) {
		writer.Set(result, func(component.CopyResult) { writer.Close() })
	}
	send := func(call component.HostCall, args []component.Value) ([]component.Value, error) {
		socket := table.find(args[0])
		reader := args[1].(*component.StreamReader)
		completion, value, err := newStatus(call)
		if err != nil {
			return nil, err
		}
		conn := socket.acquire(true)
		if conn == nil {
			reader.Close()
			resolve(completion, socketErr(socketInvalidState))
			return []component.Value{value}, nil
		}
		stop, err := socketDeadline(call, conn.SetWriteDeadline)
		if err != nil {
			socket.release()
			reader.Close()
			resolve(completion, socketIOError(err))
			return []component.Value{value}, nil
		}
		streamio.Write(call, reader, streamio.ChunkSize, func(_ context.Context, data []byte) error {
			return streamio.WriteAll(conn, data)
		}, func() error {
			defer socket.release()
			stop()
			return conn.CloseWrite()
		}, func(err error) {
			resolve(completion, socketIOError(err))
		})
		return []component.Value{value}, nil
	}
	receive := func(call component.HostCall, args []component.Value) ([]component.Value, error) {
		socket := table.find(args[0])
		completion, value, err := newStatus(call)
		if err != nil {
			return nil, err
		}
		writer, stream, err := call.Instance.NewStream(component.PrimitiveDesc{Prim: "u8"})
		if err != nil {
			return nil, err
		}
		result := []component.Value{[]component.Value{stream, value}}
		conn := socket.acquire(false)
		if conn == nil {
			writer.Close()
			resolve(completion, socketErr(socketInvalidState))
			return result, nil
		}
		var stop func()
		streamio.Read(call, writer, streamio.ChunkSize, func(ctx context.Context, data []byte) (int, error) {
			if stop == nil {
				var err error
				stop, err = socketDeadline(ctx, conn.SetReadDeadline)
				if err != nil {
					return 0, err
				}
			}
			return conn.Read(data)
		}, func() error {
			defer socket.release()
			if stop != nil {
				stop()
			}
			_ = conn.CloseRead()
			return nil
		}, func(err error) {
			resolve(completion, socketIOError(err))
		})
		return result, nil
	}
	getAddress := func(remote bool) component.HostFunc {
		return func(_ context.Context, args []component.Value) ([]component.Value, error) {
			return []component.Value{table.find(args[0]).getAddress(remote)}, nil
		}
	}
	listen := func(call component.HostCall, args []component.Value) ([]component.Value, error) {
		if !call.CanPost() {
			return nil, errors.New("wasi p3: TCP listeners require an asynchronous export")
		}
		socket := table.find(args[0])
		writer, value, err := call.Instance.NewStream(component.OwnDesc{ResourceType: tcpResource})
		if err != nil {
			return nil, err
		}
		listener, code := socket.listen(call, policy)
		if code.IsErr {
			writer.Close()
			return []component.Value{code}, nil
		}
		startTCPAccept(call, writer, socket, listener, table, policy)
		return []component.Value{socketOK(value)}, nil
	}
	connect := component.HostFunc(func(ctx context.Context, args []component.Value) ([]component.Value, error) {
		return []component.Value{table.find(args[0]).connect(ctx, policy, args[1])}, nil
	})
	connectInBackground := connect.Async()
	connectAsync := func(ctx context.Context, args []component.Value, call *component.AsyncCall) error {
		if !call.CanDefer() {
			return connectInBackground(ctx, args, call)
		}
		if ctx.Err() != nil {
			return nil
		}
		socket := table.find(args[0])
		if !socket.validConnectAddress(wasiip.DecodeSocketAddress(args[1])) {
			// Reject malformed remote addresses on the scheduler. Only an
			// actual dial or its policy callback can block.
			return call.Resolve([]component.Value{socketErr(socketInvalidArgument)})
		}
		return connectInBackground(ctx, args, call)
	}
	connectType := t.Func([]component.TypeRef{borrow, address}, status)
	connectType.Async = true
	opts := []component.Option{
		component.WithResourceTag(socketInterface, "tcp-socket", tcpResource),
		component.WithResourcesHook(table.attach),
		component.WithHostResourceDtor(tcpResource, closeSocket),
		importFunc(t, socketInterface, "[static]tcp-socket.create", []component.TypeRef{family}, t.Result(own, code), create),
		importFunc(t, socketInterface, "[method]tcp-socket.get-address-family", []component.TypeRef{borrow}, family,
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				return []component.Value{table.find(args[0]).family}, nil
			}),
		importFunc(t, socketInterface, "[method]tcp-socket.get-is-listening", []component.TypeRef{borrow}, component.Prim("bool"),
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				socket := table.find(args[0])
				socket.mu.Lock()
				defer socket.mu.Unlock()
				return []component.Value{socket.listener != nil}, nil
			}),
		importFunc(t, socketInterface, "[method]tcp-socket.get-local-address", []component.TypeRef{borrow}, t.Result(address, code), getAddress(false)),
		importFunc(t, socketInterface, "[method]tcp-socket.get-remote-address", []component.TypeRef{borrow}, t.Result(address, code), getAddress(true)),
		importFunc(t, socketInterface, "[method]tcp-socket.bind", []component.TypeRef{borrow, address}, status,
			func(ctx context.Context, args []component.Value) ([]component.Value, error) {
				socket := table.find(args[0])
				addr := wasiip.DecodeSocketAddress(args[1])
				return []component.Value{socket.bind(ctx, policy, addr)}, nil
			}),
		component.WithInstanceImport(socketInterface, "[method]tcp-socket.listen", listen, t.Func([]component.TypeRef{borrow}, t.Result(ownedSockets, code)), resolver),
		component.WithImportModes(socketInterface, "[method]tcp-socket.connect", connect, connectAsync, connectType, resolver),
		component.WithInstanceImport(socketInterface, "[method]tcp-socket.send", send, t.Func([]component.TypeRef{borrow, bytes}, future), resolver),
		component.WithInstanceImport(socketInterface, "[method]tcp-socket.receive", receive, t.Func([]component.TypeRef{borrow}, t.Tuple(bytes, future)), resolver),
	}
	for _, option := range wasiip.TCPOptions {
		typ := component.Prim(option.TypeName)
		get := func(_ context.Context, args []component.Value) ([]component.Value, error) {
			s := table.find(args[0])
			s.mu.Lock()
			defer s.mu.Unlock()
			target, err := s.optionSocket()
			if err != nil {
				return []component.Value{socketIOError(err)}, nil
			}
			value, err := target.GetTCPOption(option.ID, s.family == 1)
			if err != nil {
				return []component.Value{socketIOError(err)}, nil
			}
			return []component.Value{socketOK(option.Value(value))}, nil
		}
		set := func(_ context.Context, args []component.Value) ([]component.Value, error) {
			value := wasiip.TCPOptionValue(args[1])
			if value == 0 && option.ID != socketnet.KeepAlive {
				return []component.Value{socketErr(socketInvalidArgument)}, nil
			}
			s := table.find(args[0])
			s.mu.Lock()
			defer s.mu.Unlock()
			target, err := s.optionSocket()
			if err == nil {
				err = target.SetTCPOption(option.ID, s.family == 1, value)
			}
			return []component.Value{socketIOError(err)}, nil
		}
		opts = append(opts,
			importFunc(t, socketInterface, "[method]tcp-socket.get-"+option.Name, []component.TypeRef{borrow}, t.Result(typ, code), get),
			importFunc(t, socketInterface, "[method]tcp-socket.set-"+option.Name, []component.TypeRef{borrow, typ}, status, set),
		)
	}
	return append(opts, importFunc(t, socketInterface, "[method]tcp-socket.set-listen-backlog-size", []component.TypeRef{borrow, component.Prim("u64")}, status,
		func(_ context.Context, args []component.Value) ([]component.Value, error) {
			socket := table.find(args[0])
			return []component.Value{socket.setBacklog(args[1].(uint64))}, nil
		}))
}

func (s *tcpSocket) validConnectAddress(addr netip.AddrPort) bool {
	return socketnet.ValidTCPAddress(s.family == 1, addr, true)
}

func (s *tcpSocket) connect(ctx context.Context, policy SocketPolicy, value component.Value) component.ResultValue {
	addr := wasiip.DecodeSocketAddress(value)
	if !s.validConnectAddress(addr) {
		return socketErr(socketInvalidArgument)
	}
	if !policy(ctx, TCPConnect, addr) {
		return socketErr(socketDenied)
	}
	s.mu.Lock()
	if s.dialed || s.listener != nil || s.refs == 0 {
		s.mu.Unlock()
		return socketErr(socketInvalidState)
	}
	s.dialed = true
	binding := s.binding
	s.binding = nil
	ctx, cancel := context.WithCancel(ctx)
	s.connectCancel = cancel
	s.mu.Unlock()

	var conn *socketnet.TCPConn
	var err error
	if binding == nil {
		conn, err = socketnet.DialTCP(ctx, netip.AddrPort{}, addr)
	} else {
		conn, err = binding.Connect(ctx, addr)
	}
	cancel()
	return s.finishConnect(conn, err)
}

func (s *tcpSocket) finishConnect(conn *socketnet.TCPConn, err error) component.ResultValue {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.connectCancel = nil
	if s.refs == 0 {
		if conn != nil {
			_ = conn.Close()
		}
		s.budget.release()
		return socketErr(socketInvalidState)
	}
	if err != nil {
		return socketIOError(err)
	}
	s.connection = conn
	return socketOK(nil)
}

func (s *tcpSocket) acquire(write bool) *socketnet.TCPConn {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.connection == nil || write && s.sent || !write && s.received {
		return nil
	}
	if write {
		s.sent = true
	} else {
		s.received = true
	}
	s.refs++
	return s.connection
}

func (s *tcpSocket) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refs--
	if s.refs == 0 {
		if s.connectCancel != nil {
			// The connect owns the native socket until it finishes.
			s.connectCancel()
			return
		}
		if s.connection != nil {
			_ = s.connection.Close()
			s.connection = nil
		}
		if s.binding != nil {
			_ = s.binding.Close()
			s.binding = nil
		}
		if s.listener != nil {
			_ = s.listener.Close()
			s.listener = nil
		}
		s.budget.release()
	}
}
