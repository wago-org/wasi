package wasihttp

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptrace"
	"sync"
	"time"

	component "github.com/wago-org/component-model"
)

var errConnectTimeout = errors.New("wasi http: connection timed out")
var errReadTimeout = errors.New("wasi http: response body read timed out")

// Timeouts sets optional connection, first-byte, and between-byte time limits.
// Values are nanoseconds, ordered as in the WASI request-options resource.
type Timeouts [3]component.Value

type RequestDeadlines struct {
	ctx     context.Context
	cancel  context.CancelCauseFunc
	connect *time.Timer
	first   time.Duration
	between time.Duration
}

const noTimeout = -1

func duration(value component.Value) time.Duration {
	if value == nil {
		return noTimeout
	}
	return time.Duration(min(value.(uint64), math.MaxInt64))
}

// Start binds the transport's connection timer to net/http's GotConn event.
// Custom transports can publish the same event through httptrace.
func (t Timeouts) Start(req *http.Request) (*http.Request, *RequestDeadlines) {
	if t[0] == nil && t[1] == nil && t[2] == nil {
		return req, nil
	}
	ctx, cancel := context.WithCancelCause(req.Context())
	d := &RequestDeadlines{ctx: ctx, cancel: cancel, first: duration(t[1]), between: duration(t[2])}
	if limit := duration(t[0]); limit != noTimeout {
		d.connect = time.AfterFunc(limit, func() { cancel(errConnectTimeout) })
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { d.stopConnect() }})
	}
	return req.WithContext(ctx), d
}

func (d *RequestDeadlines) stopConnect() {
	if d != nil && d.connect != nil {
		d.connect.Stop()
	}
}

// EndConnect shuts off the connection timer for transports without httptrace
// and exposes an expired request deadline as the relevant transport error.
func (d *RequestDeadlines) EndConnect(err error) error {
	if d == nil {
		return err
	}
	d.stopConnect()
	if err != nil {
		cause := context.Cause(d.ctx)
		d.cancel(nil)
		if errors.Is(cause, errConnectTimeout) {
			return cause
		}
		return err
	}
	if cause := context.Cause(d.ctx); errors.Is(cause, errConnectTimeout) {
		d.cancel(nil)
		return cause
	}
	return nil
}

func (d *RequestDeadlines) Body(body io.ReadCloser) io.ReadCloser {
	if d == nil {
		return body
	}
	return &deadlineBody{ReadCloser: body, deadlines: d, first: true}
}

type deadlineBody struct {
	io.ReadCloser
	deadlines *RequestDeadlines
	first     bool
	closeOnce sync.Once
	closeErr  error
}

func (b *deadlineBody) Close() error {
	b.closeOnce.Do(func() {
		b.closeErr = b.ReadCloser.Close()
		if b.deadlines != nil {
			b.deadlines.cancel(nil)
		}
	})
	return b.closeErr
}

func (b *deadlineBody) Read(data []byte) (int, error) {
	d := b.deadlines
	limit := d.between
	if b.first {
		limit = d.first
	}
	if limit == noTimeout {
		n, err := b.ReadCloser.Read(data)
		b.first = b.first && n == 0
		return n, err
	}
	timer := time.AfterFunc(limit, func() {
		d.cancel(errReadTimeout)
		_ = b.Close()
	})
	n, err := b.ReadCloser.Read(data)
	timer.Stop()
	b.first = b.first && n == 0
	if cause := context.Cause(d.ctx); errors.Is(cause, errReadTimeout) {
		return n, cause
	}
	return n, err
}
