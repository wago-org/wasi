//go:build tinygo

package wasi

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"sync"
	"syscall"
	"time"
)

// HTTPTransport uses the WASI TCP backend for HTTP/1.1 on TinyGo hosts.
type HTTPTransport struct {
	policy SocketPolicy
	lookup func(context.Context, string) ([]netip.Addr, error)
	rootCA string
	mu     sync.Mutex
	idle   map[string]*tinyHTTPConn
}

type tinyHTTPConn struct {
	net.Conn
	reader *bufio.Reader
	idle   *time.Timer
}

func newHTTPTransport(policy SocketPolicy, lookup func(context.Context, string) ([]netip.Addr, error)) *HTTPTransport {
	return &HTTPTransport{policy: policy, lookup: lookup}
}

func (t *HTTPTransport) CloseIdleConnections() {
	t.mu.Lock()
	idle := t.idle
	t.idle = nil
	t.mu.Unlock()
	for _, conn := range idle {
		conn.idle.Stop()
		_ = conn.Close()
	}
}

func (t *HTTPTransport) takeIdle(address string) *tinyHTTPConn {
	t.mu.Lock()
	defer t.mu.Unlock()
	conn := t.idle[address]
	if conn != nil {
		delete(t.idle, address)
		conn.idle.Stop()
	}
	return conn
}

func (t *HTTPTransport) keepIdle(address string, conn *tinyHTTPConn) {
	t.mu.Lock()
	if len(t.idle) >= 64 || t.idle[address] != nil {
		t.mu.Unlock()
		_ = conn.Close()
		return
	}
	if t.idle == nil {
		t.idle = make(map[string]*tinyHTTPConn)
	}
	t.idle[address] = conn
	var timer *time.Timer
	timer = time.AfterFunc(30*time.Second, func() {
		t.mu.Lock()
		active := t.idle[address] == conn && conn.idle == timer
		if active {
			delete(t.idle, address)
		}
		t.mu.Unlock()
		if active {
			_ = conn.Close()
		}
	})
	conn.idle = timer
	t.mu.Unlock()
}

func (t *HTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return t.roundTrip(req, true)
}

func (t *HTTPTransport) roundTrip(req *http.Request, allowReuse bool) (*http.Response, error) {
	body := req.Body
	defer func() {
		if body != nil {
			_ = body.Close()
		}
	}()
	if req.URL == nil || req.URL.Hostname() == "" || req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return nil, errors.New("wasi: HTTP transport requires an http or https URL")
	}
	dial := dialPlainHTTP
	defaultPort := "80"
	if req.URL.Scheme == "https" {
		dial, defaultPort = t.dialHTTPS, "443"
	}
	port := req.URL.Port()
	if port == "" {
		port = defaultPort
	}
	ctx := req.Context()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	address := net.JoinHostPort(req.URL.Hostname(), port)
	key := req.URL.Scheme + "://" + address
	var conn *tinyHTTPConn
	if allowReuse {
		conn = t.takeIdle(key)
	}
	reused := conn != nil
	if !reused {
		wire, err := dialHTTP(ctx, "tcp", address, t.policy, t.lookup, dial)
		if err != nil {
			return nil, err
		}
		conn = &tinyHTTPConn{Conn: wire, reader: bufio.NewReader(wire)}
	}
	var upload *tinyHTTPUpload
	wireRequest := req
	if body != nil && body != http.NoBody {
		upload = &tinyHTTPUpload{ReadCloser: body}
		wireRequest = new(http.Request)
		*wireRequest = *req
		wireRequest.Body = upload
	}
	abort := func() {
		_ = conn.Close()
		if upload != nil {
			_ = upload.Close()
		}
	}
	stop := context.AfterFunc(ctx, abort)
	closeConn := func() {
		stop()
		abort()
	}
	trace := httptrace.ContextClientTrace(ctx)
	if trace != nil && trace.GotConn != nil {
		trace.GotConn(httptrace.GotConnInfo{Conn: conn.Conn, Reused: reused, WasIdle: reused})
	}
	retry := func(err error) (*http.Response, error) {
		closeConn()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if reused && (req.Body == nil || req.Body == http.NoBody) && retryableHTTPError(err) {
			switch req.Method {
			case "", http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
				return t.roundTrip(req, false)
			}
		}
		return nil, err
	}
	body = nil // Write owns the request body once started.
	write := func() error {
		err := wireRequest.Write(conn)
		if trace != nil && trace.WroteRequest != nil {
			trace.WroteRequest(httptrace.WroteRequestInfo{Err: err})
		}
		return err
	}
	var written chan error
	if upload != nil {
		written = make(chan error, 1)
		go func() {
			err := write()
			written <- err
			if err != nil {
				_ = conn.SetReadDeadline(time.Now())
			}
		}()
	} else if err := write(); err != nil {
		return retry(err)
	}
	for i := 0; i < 16; i++ {
		resp, err := http.ReadResponse(conn.reader, req)
		if err != nil {
			select {
			case writeErr := <-written:
				if writeErr != nil {
					err = writeErr
				}
			default:
			}
			return retry(err)
		}
		if resp.StatusCode >= 200 || resp.StatusCode == http.StatusSwitchingProtocols {
			reusable := !req.Close && !resp.Close && resp.StatusCode != http.StatusSwitchingProtocols
			release := func(fullyRead bool) {
				requestSent := written == nil
				select {
				case writeErr := <-written:
					requestSent = writeErr == nil
				default:
				}
				if fullyRead && reusable && requestSent && conn.reader.Buffered() == 0 && stop() && ctx.Err() == nil {
					t.keepIdle(key, conn)
					return
				}
				closeConn()
			}
			if resp.Body == http.NoBody {
				release(true)
				return resp, nil
			}
			resp.Body = &tinyHTTPBody{ReadCloser: resp.Body, release: release}
			return resp, nil
		}
		_ = resp.Body.Close()
	}
	closeConn()
	return nil, errors.New("wasi: too many informational HTTP responses")
}

type tinyHTTPUpload struct {
	io.ReadCloser
	once sync.Once
	err  error
}

func (b *tinyHTTPUpload) Close() error {
	b.once.Do(func() { b.err = b.ReadCloser.Close() })
	return b.err
}

func retryableHTTPError(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}

type tinyHTTPBody struct {
	io.ReadCloser
	release     func(fullyRead bool)
	releaseOnce sync.Once
	closeOnce   sync.Once
	err         error
}

func (b *tinyHTTPBody) Read(dst []byte) (int, error) {
	n, err := b.ReadCloser.Read(dst)
	if err != nil {
		b.releaseOnce.Do(func() { b.release(errors.Is(err, io.EOF)) })
	}
	return n, err
}

func (b *tinyHTTPBody) Close() error {
	b.closeOnce.Do(func() {
		b.releaseOnce.Do(func() { b.release(false) })
		b.err = b.ReadCloser.Close()
	})
	return b.err
}
