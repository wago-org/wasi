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

// HTTPHandler serves the same component with a fresh instance for each request
// and a shared compile cache. Call Close outside requests. If you supplied a
// component service, close the handler before closing that service.
type HTTPHandler struct {
	mu        sync.Mutex
	active    sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
	handler   http.Handler
	release   func() error
}

func (h *HTTPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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

// NewHTTPHandler serves a Preview 2 or Preview 3 HTTP component. It selects
// the preview from the exports, preferring Preview 3 when both are present.
func NewHTTPHandler(components component.Service, wasm []byte, cfg CommandConfig, opts ...component.Option) (*HTTPHandler, error) {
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
	options := append([]component.Option{component.WithCompileCache(cache)}, opts...)
	return newHTTPHandler(components, wasm, cfg, name, preview, release, options...)
}

// PrepareHTTPHandler opens a Preview 2 or Preview 3 HTTP component and owns
// its runtime. Each request gets a fresh instance and reuses the decoded
// component and compiled code. Close the handler when the server shuts down.
// Host functions and streams supplied here must support concurrent requests.
func PrepareHTTPHandler(ctx context.Context, wasm []byte, cfg CommandConfig, opts ...component.Option) (*HTTPHandler, error) {
	return PrepareHTTPHandlerWithLimits(ctx, wasm, cfg, CoreLimits{}, opts...)
}

// PrepareHTTPHandlerWithLimits is PrepareHTTPHandler with explicit aggregate
// limits on live core instances and their declared maximum linear memory
// across requests. Zero fields use the Component Model runtime defaults.
func PrepareHTTPHandlerWithLimits(ctx context.Context, wasm []byte, cfg CommandConfig, limits CoreLimits, opts ...component.Option) (*HTTPHandler, error) {
	guest, err := NewComponentWithLimits(ctx, wasm, limits)
	if err != nil {
		return nil, err
	}
	name, preview, err := selectHTTPHandlerExport(guest.prepared.InterfaceExports())
	if err != nil {
		return nil, errors.Join(err, guest.Close())
	}
	service := preparedService{prepared: guest.prepared}
	return newHTTPHandler(service, nil, cfg, name, preview, guest.Close, opts...)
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

func newHTTPHandler(components component.Service, wasm []byte, cfg CommandConfig, name string, preview int, release func() error, opts ...component.Option) (*HTTPHandler, error) {
	var handler http.Handler
	var err error
	if preview == 3 {
		handler, err = p3.NewHTTPHandlerExport(components, wasm, name, cfg.preview3(), opts...)
	} else {
		cfg.Stdout, cfg.Stderr = commandconfig.OutputPair(cfg.Stdout, cfg.Stderr)
		handler, err = p2.NewHTTPHandlerExport(components, wasm, name, cfg.preview2(), opts...)
	}
	if err != nil {
		return nil, errors.Join(err, release())
	}
	return &HTTPHandler{handler: handler, release: release}, nil
}

// NewHTTPTransport builds an HTTP transport that uses the same TCP
// backend as WASI sockets, including on TinyGo. The policy must allow
// TCPConnect to the resolved address. A nil policy denies all connections,
// and a nil lookup permits only numeric addresses. Share the transport
// among requests using the same permissions, so connections can be reused
// when supported by the host. The TinyGo transport uses HTTP/1.1 and system
// libcurl for HTTPS on macOS and on Linux builds tagged wasi_libcurl.
func NewHTTPTransport(policy SocketPolicy, lookup func(context.Context, string) ([]netip.Addr, error)) *HTTPTransport {
	return newHTTPTransport(policy, lookup)
}

// HTTPTransportConfig configures outbound HTTP capabilities and trust.
type HTTPTransportConfig struct {
	SocketPolicy SocketPolicy
	LookupIP     func(context.Context, string) ([]netip.Addr, error)
	// RootCAFile supplies a PEM CA bundle for HTTPS with private trust roots.
	// Leave it empty to use the host's default trust configuration.
	RootCAFile string
}

// NewHTTPTransportWithConfig builds a transport with optional custom HTTPS roots.
func NewHTTPTransportWithConfig(cfg HTTPTransportConfig) (*HTTPTransport, error) {
	transport := NewHTTPTransport(cfg.SocketPolicy, cfg.LookupIP)
	if cfg.RootCAFile != "" {
		if err := setHTTPTransportRootCA(transport, cfg.RootCAFile); err != nil {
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
