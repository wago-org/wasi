package wasi

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"sync"
	"time"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/commandconfig"
	"github.com/wago-org/wasi/internal/socketnet"
	"github.com/wago-org/wasi/internal/wasiiface"
	"github.com/wago-org/wasi/internal/wasiip"
	"github.com/wago-org/wasi/p2"
	"github.com/wago-org/wasi/p3"
)

// HTTPHandler serves a Preview 2 or Preview 3 HTTP component with a fresh
// instance for each request and reused compiled code. Call Close when the
// server shuts down.
type HTTPHandler struct {
	mu        sync.Mutex
	active    sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
	handler   http.Handler
	release   func() error
}

func (h *HTTPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h == nil {
		http.Error(w, "component handler is closed", http.StatusServiceUnavailable)
		return
	}
	h.mu.Lock()
	handler := h.handler
	if handler == nil {
		h.mu.Unlock()
		http.Error(w, "component handler is closed", http.StatusServiceUnavailable)
		return
	}
	h.active.Add(1)
	h.mu.Unlock()
	defer h.active.Done()
	handler.ServeHTTP(w, r)
}

// Close rejects new requests, waits for in-flight requests, and releases
// cached compilation state.
func (h *HTTPHandler) Close() error {
	if h == nil {
		return nil
	}
	h.closeOnce.Do(func() {
		h.mu.Lock()
		release := h.release
		h.handler, h.release = nil, nil
		h.mu.Unlock()
		h.active.Wait()
		if release != nil {
			h.closeErr = release()
		}
	})
	return h.closeErr
}

// NewHTTPHandler serves a Preview 2 or Preview 3 HTTP component on a
// caller-owned *component.Runtime (or any component.Service) using Go's
// net/http. It detects the preview from the component's exports (preferring
// Preview 3 if both are present) and creates a fresh instance per request.
// Close releases compiled code without closing rt.
func NewHTTPHandler(ctx context.Context, rt component.Service, wasm []byte, opts ...Option) (*HTTPHandler, error) {
	if ctx == nil {
		return nil, errors.New("wasi: nil context")
	}
	if rt == nil {
		return nil, errors.New("wasi: nil runtime")
	}
	cfg, err := resolveConfig(opts, nil)
	if err != nil {
		return nil, err
	}
	if cr, ok := rt.(*component.Runtime); ok {
		guest, err := NewComponent(ctx, cr, wasm, opts...)
		if err != nil {
			return nil, err
		}
		name, preview, err := selectHTTPHandlerExport(guest.InterfaceExports())
		if err != nil {
			return nil, errors.Join(err, guest.Close())
		}
		return newHTTPHandler(compiledService{compiled: guest.compiled}, nil, cfg, name, preview, guest.Close)
	}
	exports, err := component.InterfaceExports(wasm)
	if err != nil {
		return nil, err
	}
	name, preview, err := selectHTTPHandlerExport(exports)
	if err != nil {
		return nil, err
	}
	cache := component.NewCompileCache()
	release := func() error { return cache.Close(context.Background()) }
	compOpts := append([]component.Option{component.WithCompileCache(cache)}, cfg.componentOpts...)
	cfg.componentOpts = compOpts
	return newHTTPHandler(rt, wasm, cfg, name, preview, release)
}

func selectHTTPHandlerExport(exports []component.InterfaceExport) (string, int, error) {
	var preview2, preview3 string
	var duplicatePreview2 bool
	for _, export := range exports {
		switch {
		case wasiiface.Matches(export.Interface, "wasi:http/handler@0.3"):
			if preview3 != "" {
				return "", 0, errors.New("wasi p3: multiple HTTP handler exports")
			}
			preview3 = export.Name
		case wasiiface.Matches(export.Interface, "wasi:http/incoming-handler@0.2"):
			duplicatePreview2 = preview2 != ""
			preview2 = export.Name
		}
	}
	if preview3 != "" {
		return preview3, 3, nil
	}
	if duplicatePreview2 {
		return "", 0, errors.New("wasi p2: multiple HTTP incoming-handler exports")
	}
	if preview2 != "" {
		return preview2, 2, nil
	}
	return "", 0, errors.New("wasi: component has no WASI HTTP handler export")
}

func newHTTPHandler(components component.Service, wasm []byte, cfg runConfig, name string, preview int, release func() error) (*HTTPHandler, error) {
	var handler http.Handler
	var err error
	if preview == 3 {
		handler, err = p3.NewHTTPHandlerExport(components, wasm, name, cfg.preview3(), cfg.componentOpts...)
	} else {
		cfg.stdout, cfg.stderr = commandconfig.OutputPair(cfg.stdout, cfg.stderr)
		handler, err = p2.NewHTTPHandlerExport(components, wasm, name, cfg.preview2(), cfg.componentOpts...)
	}
	if err != nil {
		return nil, errors.Join(err, release())
	}
	return &HTTPHandler{handler: handler, release: release}, nil
}

// HTTPTransportOption configures an outbound WASI HTTPTransport.
type HTTPTransportOption func(*httpTransportConfig)

type httpTransportConfig struct {
	policy     SocketPolicy
	lookup     func(context.Context, string) ([]netip.Addr, error)
	rootCAFile string
}

// WithTransportPolicy sets the SocketPolicy checked on every outbound TCP
// connection. Nil denies all outbound connections.
func WithTransportPolicy(policy SocketPolicy) HTTPTransportOption {
	return func(c *httpTransportConfig) { c.policy = policy }
}

// WithTransportTCP permits outbound HTTP connections only to the listed
// resolved endpoints.
func WithTransportTCP(endpoints ...netip.AddrPort) HTTPTransportOption {
	allowed := append([]netip.AddrPort(nil), endpoints...)
	return WithTransportPolicy(func(_ context.Context, op SocketOperation, addr netip.AddrPort) bool {
		if op != TCPConnect {
			return false
		}
		for _, ep := range allowed {
			if addr == ep {
				return true
			}
		}
		return false
	})
}

// WithTransportDNS sets the DNS resolver used by the transport. Nil permits
// only numeric IP literals.
func WithTransportDNS(lookup func(context.Context, string) ([]netip.Addr, error)) HTTPTransportOption {
	return func(c *httpTransportConfig) { c.lookup = lookup }
}

// WithRootCAFile configures a PEM CA bundle for HTTPS with private trust roots.
func WithRootCAFile(path string) HTTPTransportOption {
	return func(c *httpTransportConfig) { c.rootCAFile = path }
}

// NewHTTPTransport builds a pooled HTTP/HTTPS transport that enforces the
// configured SocketPolicy on every resolved destination address. With no
// options, all outbound connections are denied.
func NewHTTPTransport(opts ...HTTPTransportOption) (*HTTPTransport, error) {
	var cfg httpTransportConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	transport := newHTTPTransport(cfg.policy, cfg.lookup)
	if cfg.rootCAFile != "" {
		if err := setHTTPTransportRootCA(transport, cfg.rootCAFile); err != nil {
			return nil, fmt.Errorf("wasi HTTP transport: load roots: %w", err)
		}
	}
	return transport, nil
}

type httpDialEndpoint func(context.Context, string, netip.AddrPort) (net.Conn, error)

func dialPlainHTTP(ctx context.Context, _ string, destination netip.AddrPort) (net.Conn, error) {
	return socketnet.DialTCP(ctx, netip.AddrPort{}, destination)
}

func dialHTTP(ctx context.Context, network, address string, policy SocketPolicy, lookup func(context.Context, string) ([]netip.Addr, error), dial httpDialEndpoint) (net.Conn, error) {
	if policy == nil {
		return nil, os.ErrPermission
	}
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 {
		return nil, errors.New("wasi HTTP transport: invalid TCP port")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	var addresses []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" {
			return nil, os.ErrPermission
		}
		addresses = []netip.Addr{ip.Unmap()}
	} else {
		var failure wasiip.Failure
		addresses, failure = wasiip.Resolve(ctx, lookup, host)
		if failure != wasiip.Success {
			if failure == wasiip.AccessDenied {
				return nil, os.ErrPermission
			}
			return nil, wasiip.NewNameResolutionError(host, failure)
		}
	}

	var refused error = os.ErrPermission
	for _, ip := range addresses {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if network == "tcp4" && !ip.Is4() || network == "tcp6" && !ip.Is6() {
			continue
		}
		destination := netip.AddrPortFrom(ip, uint16(port))
		if !policy(ctx, TCPConnect, destination) {
			continue
		}
		conn, err := dial(ctx, host, destination)
		if err == nil {
			return conn, nil
		}
		refused = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, refused
}
