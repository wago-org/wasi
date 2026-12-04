package p3

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/socketnet"
	"github.com/wago-org/wasi/internal/wasiip"
)

func (s *tcpSocket) getAddress(remote bool) component.ResultValue {
	s.mu.Lock()
	defer s.mu.Unlock()
	var addr netip.AddrPort
	switch {
	case s.connection != nil:
		addr = s.connection.LocalAddrPort()
		if remote {
			addr = s.connection.RemoteAddrPort()
		}
	case !remote && s.listener != nil:
		addr = s.listener.LocalAddrPort()
	case !remote && s.binding != nil && s.binding.LocalAddrPort().IsValid():
		addr = s.binding.LocalAddrPort()
	default:
		return socketErr(socketInvalidState)
	}
	return socketOK(wasiip.EncodeSocketAddress(addr))
}

func (s *tcpSocket) bind(ctx context.Context, policy SocketPolicy, addr netip.AddrPort) component.ResultValue {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bindLocked(ctx, policy, addr)
}

func (s *tcpSocket) bindLocked(ctx context.Context, policy SocketPolicy, addr netip.AddrPort) component.ResultValue {
	if s.dialed || s.listener != nil || s.refs == 0 || s.binding != nil && s.binding.LocalAddrPort().IsValid() {
		return socketErr(socketInvalidState)
	}
	if !socketnet.ValidTCPAddress(s.family == 1, addr, false) {
		return socketErr(socketInvalidArgument)
	}
	if !policy(ctx, TCPBind, addr) {
		return socketErr(socketDenied)
	}
	if s.binding == nil {
		binding, err := socketnet.BindTCP(addr)
		if err != nil {
			return socketIOError(err)
		}
		s.binding = binding
		return socketOK(nil)
	}
	return socketIOError(s.binding.Bind(addr))
}

func (s *tcpSocket) setBacklog(backlog uint64) component.ResultValue {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case backlog == 0:
		return socketErr(socketInvalidArgument)
	case s.dialed || s.refs == 0:
		return socketErr(socketInvalidState)
	case s.listener != nil:
		return socketIOError(s.listener.SetBacklog(backlog))
	default:
		s.backlog = backlog
		return socketOK(nil)
	}
}

func (s *tcpSocket) listen(ctx context.Context, policy SocketPolicy) (*socketnet.TCPListener, component.ResultValue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dialed || s.listener != nil || s.refs == 0 {
		return nil, socketErr(socketInvalidState)
	}
	implicit := s.binding == nil || !s.binding.LocalAddrPort().IsValid()
	if implicit {
		local := netip.IPv4Unspecified()
		if s.family == 1 {
			local = netip.IPv6Unspecified()
		}
		if status := s.bindLocked(ctx, policy, netip.AddrPortFrom(local, 0)); status.IsErr {
			return nil, status
		}
		defer func() {
			if s.binding != nil {
				_ = s.binding.Close()
				s.binding = nil
			}
		}()
	}
	// Port zero requests an ephemeral port. Authorize the endpoint the
	// listener will actually occupy after the kernel assigns it.
	if !policy(ctx, TCPListen, s.binding.LocalAddrPort()) {
		return nil, socketErr(socketDenied)
	}
	listener, err := s.binding.Listen(s.backlog)
	if err != nil {
		if !s.binding.LocalAddrPort().IsValid() {
			s.binding = nil
		}
		return nil, socketIOError(err)
	}
	s.binding = nil
	s.listener = listener
	s.refs++
	return listener, socketOK(nil)
}

func (s *tcpSocket) optionSocket() (socketnet.TCPOptions, error) {
	switch {
	case s.connection != nil:
		return s.connection, nil
	case s.listener != nil:
		return s.listener, nil
	case s.dialed || s.refs == 0:
		return nil, net.ErrClosed
	case s.binding != nil:
		return s.binding, nil
	default:
		binding, err := socketnet.OpenTCP(s.family == 1)
		if err != nil {
			return nil, err
		}
		s.binding = binding
		return binding, nil
	}
}

func startTCPAccept(call component.HostCall, writer *component.StreamWriter, socket *tcpSocket, listener *socketnet.TCPListener, table *socketTable[tcpSocket], policy SocketPolicy) {
	ctx, cancel := context.WithCancel(call)
	var release sync.Once
	closeStream := func() {
		cancel()
		release.Do(socket.release)
	}
	writer.OnClose(closeStream)
	go func() {
		defer closeStream()
		defer func() {
			_ = call.Post(func() error {
				writer.Cancel()
				writer.Close()
				return nil
			})
		}()
		stop, err := socketDeadline(ctx, listener.SetDeadline)
		if err != nil {
			return
		}
		defer stop()
		for ctx.Err() == nil {
			conn, err := listener.AcceptTCPRetrying(ctx)
			if err != nil {
				return
			}
			if !policy(ctx, TCPAccept, conn.RemoteAddrPort()) {
				_ = conn.Close()
				continue
			}
			if !sendTCPAccept(ctx, call, writer, socket.family, conn, table) {
				return
			}
		}
	}()
}

// Park at most one accepted connection in the stream. The receiving guest
// gets a distinct owning handle on transfer. An unconsumed connection stays
// registered with the resource table so instance shutdown can release it.
func sendTCPAccept(ctx context.Context, call component.HostCall, writer *component.StreamWriter, family uint32, conn *socketnet.TCPConn, table *socketTable[tcpSocket]) bool {
	var claimed atomic.Bool
	done := make(chan bool, 1)
	err := call.Post(func() error {
		if !claimed.CompareAndSwap(false, true) {
			return nil
		}
		client := &tcpSocket{budget: table.budget, family: family, refs: 1, dialed: true, connection: conn}
		rep, temporary, ok := table.addHandle(client)
		if !ok {
			_ = conn.Close()
			// A rejected connection need not end the listener. Dropping a
			// different socket can make room before the next accept.
			done <- true
			return nil
		}
		writer.Write([]component.Value{rep}, func(_ component.CopyResult, transferred uint32) {
			if err := table.resources.Drop(table.tag, temporary); err == nil && transferred == 0 {
				if unclaimed := table.remove(rep); unclaimed != nil {
					unclaimed.release()
				}
			}
			done <- transferred != 0
		})
		return nil
	})
	if err == nil {
		select {
		case transferred := <-done:
			return transferred
		case <-ctx.Done():
		}
	}
	if claimed.CompareAndSwap(false, true) {
		_ = conn.Close()
	}
	return false
}
