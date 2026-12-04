package p2

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/wasihttp"
)

const (
	httpTypes             = "wasi:http/types@0.2.0"
	httpOutgoing          = "wasi:http/outgoing-handler@0.2.0"
	httpFieldsTag         = 0x020020
	httpRequestTag        = 0x020021
	httpRequestOptionsTag = 0x020022
	httpOutgoingBodyTag   = 0x020023
	httpResponseFutureTag = 0x020024
	httpResponseTag       = 0x020025
	httpIncomingBodyTag   = 0x020026
	httpTrailersFutureTag = 0x020027
)

type httpOutgoingRequest struct {
	headers                 *wasihttp.Fields
	body                    *httpOutgoingBody
	method                  component.VariantValue
	scheme, authority, path component.Value
}

type httpOutgoingBody struct {
	reader             *io.PipeReader
	writer             *io.PipeWriter
	output             OutputStream
	upload             *wasihttp.Upload
	trailers           *wasihttp.Fields
	streamOpen, opened bool
}

type httpIncoming struct {
	response           *http.Response
	body               *asyncInput
	close              func() error
	trailer            func() http.Header
	streamOpen, opened bool
}

type httpResult[T any] struct {
	done   chan struct{}
	cancel context.CancelFunc

	mu                   sync.Mutex
	value                T
	err                  uint32
	set, dropped, failed bool
}

func (f *httpResult[T]) publish(value T, code uint32, failed bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	defer close(f.done)
	if f.dropped {
		return false
	}
	f.value, f.err, f.failed = value, code, failed
	return true
}

func (f *httpResult[T]) get() (result T, code uint32, ready, failed, taken bool) {
	select {
	case <-f.done:
	default:
		return result, 0, false, false, false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.set {
		return result, 0, true, false, true
	}
	f.set = true
	result, f.value = f.value, result
	return result, f.err, true, f.failed, false
}

func (f *httpResult[T]) drop() (value T) {
	f.mu.Lock()
	f.dropped = true
	value, f.value = f.value, value
	cancel := !f.set || f.failed
	f.mu.Unlock()
	if cancel {
		f.cancel()
	}
	return value
}

func (f *httpResult[T]) pollable() pollableValue {
	return pollableValue{
		ready: func() bool {
			select {
			case <-f.done:
				return true
			default:
				return false
			}
		},
		wait: func(ctx context.Context) error {
			select {
			case <-f.done:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}
}

type httpHost struct {
	s               *hostState
	fs              *filesystemState
	transport       http.RoundTripper
	fields          wasihttp.Resources[*wasihttp.Fields]
	requests        wasihttp.Resources[*httpOutgoingRequest]
	requestOptions  wasihttp.Resources[*wasihttp.Timeouts]
	outgoing        wasihttp.Resources[*httpOutgoingBody]
	pending         wasihttp.Resources[*httpResult[*httpIncoming]]
	responses       wasihttp.Resources[*httpIncoming]
	incoming        wasihttp.Resources[*httpIncoming]
	trailers        wasihttp.Resources[*httpResult[*wasihttp.Fields]]
	serverRequests  wasihttp.Resources[*httpIncomingRequest]
	serverResponses wasihttp.Resources[*httpOutgoingResponse]
	outParams       wasihttp.Resources[*httpResponseOut]
	t               *component.TypeTable
	code            component.TypeRef
	status          component.TypeRef
}

func httpOptions(s *hostState, fs *filesystemState, transport http.RoundTripper) (*httpHost, []component.Option) {
	limit := s.limits.MaxNetworkHandles
	closeIncoming := func(msg *httpIncoming) error {
		if msg != nil {
			return msg.close()
		}
		return nil
	}
	h := &httpHost{
		s: s, fs: fs, transport: transport, t: component.NewTypeTable(),
		fields: wasihttp.Resources[*wasihttp.Fields]{Tag: httpFieldsTag, Limit: limit},
		requests: wasihttp.Resources[*httpOutgoingRequest]{Tag: httpRequestTag, Limit: limit, Close: func(req *httpOutgoingRequest) error {
			if req != nil && req.body != nil {
				return req.body.reader.Close()
			}
			return nil
		}},
		requestOptions: wasihttp.Resources[*wasihttp.Timeouts]{Tag: httpRequestOptionsTag, Limit: limit},
		outgoing: wasihttp.Resources[*httpOutgoingBody]{Tag: httpOutgoingBodyTag, Limit: limit, Close: func(body *httpOutgoingBody) error {
			if body != nil {
				return body.writer.CloseWithError(io.ErrUnexpectedEOF)
			}
			return nil
		}},
		pending: wasihttp.Resources[*httpResult[*httpIncoming]]{Tag: httpResponseFutureTag, Limit: limit, Close: func(f *httpResult[*httpIncoming]) error {
			if f != nil {
				return closeIncoming(f.drop())
			}
			return nil
		}},
		responses: wasihttp.Resources[*httpIncoming]{Tag: httpResponseTag, Limit: limit, Close: closeIncoming},
		incoming:  wasihttp.Resources[*httpIncoming]{Tag: httpIncomingBodyTag, Limit: limit, Close: closeIncoming},
		trailers: wasihttp.Resources[*httpResult[*wasihttp.Fields]]{Tag: httpTrailersFutureTag, Limit: limit, Close: func(f *httpResult[*wasihttp.Fields]) error {
			if f != nil {
				f.drop()
			}
			return nil
		}},
	}
	h.code = wasihttp.ErrorType(h.t)
	h.status = h.t.Result(component.TypeRef{}, h.code)
	opts := wasihttp.FieldsOptions(httpTypes, &h.fields, false)
	opts = append(opts, h.bind("http-error-code", []component.TypeRef{h.t.Borrow(errorResource)}, h.t.Option(h.code),
		func(_ context.Context, args []component.Value) ([]component.Value, error) {
			h.s.mu.Lock()
			err := h.s.errors[args[0].(uint32)].err
			h.s.mu.Unlock()
			var readErr httpBodyReadError
			if errors.As(err, &readErr) {
				return []component.Value{component.VariantValue{Disc: wasihttp.ResponseReadError(readErr.error)}}, nil
			}
			return []component.Value{nil}, nil
		}))
	opts = append(opts, h.outgoingOptions()...)
	opts = append(opts, h.incomingOptions()...)
	return h, append(opts, h.sendOption())
}

func (h *httpHost) bind(name string, params []component.TypeRef, result component.TypeRef, fn component.HostFunc) component.Option {
	return wasihttp.Bind(h.t, httpTypes, name, params, result, fn)
}

func (h *httpHost) subscribe(probe pollableValue) ([]component.Value, error) {
	rep, err := h.s.addPollable(probe)
	if err != nil {
		return nil, err
	}
	return []component.Value{rep}, nil
}

func (h *httpHost) outgoingOptions() []component.Option {
	t := h.t
	request, requestRef := t.Own(httpRequestTag), t.Borrow(httpRequestTag)
	fields := t.Own(httpFieldsTag)
	body, bodyRef := t.Own(httpOutgoingBodyTag), t.Borrow(httpOutgoingBodyTag)
	option, optionRef := t.Own(httpRequestOptionsTag), t.Borrow(httpRequestOptionsTag)
	unit := t.Result(component.TypeRef{}, component.TypeRef{})
	method, scheme := wasihttp.MethodType(t), t.Option(wasihttp.SchemeType(t))
	str := t.Option(component.Prim("string"))
	opts := append(h.requests.Options(httpTypes, "outgoing-request"),
		h.bind("[constructor]outgoing-request", []component.TypeRef{fields}, request, func(_ context.Context, args []component.Value) ([]component.Value, error) {
			headers := h.fields.Take(args[0].(uint32))
			headers.Immutable = true
			return h.requests.Add(&httpOutgoingRequest{headers: headers})
		}),
		h.bind("[method]outgoing-request.headers", []component.TypeRef{requestRef}, fields, func(_ context.Context, args []component.Value) ([]component.Value, error) {
			return h.fields.Add(h.requests.Get(args[0]).headers)
		}),
		h.bind("[method]outgoing-request.body", []component.TypeRef{requestRef}, t.Result(body, component.TypeRef{}),
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				req := h.requests.Get(args[0])
				if req.body != nil {
					return []component.Value{component.ResultValue{IsErr: true}}, nil
				}
				out, handle, err := h.newOutgoingBody()
				if err != nil {
					return nil, err
				}
				req.body = out
				return wasihttp.OK(handle), nil
			}),
	)
	type attr struct {
		name string
		typ  component.TypeRef
		get  func(*httpOutgoingRequest) component.Value
		set  func(*httpOutgoingRequest, component.Value) bool
	}
	for _, a := range []attr{
		{"method", method, func(req *httpOutgoingRequest) component.Value { return req.method },
			func(req *httpOutgoingRequest, val component.Value) bool {
				method := val.(component.VariantValue)
				_, ok := wasihttp.Method(method)
				if ok {
					req.method = method
				}
				return ok
			}},
		{"scheme", scheme, func(req *httpOutgoingRequest) component.Value { return req.scheme },
			func(req *httpOutgoingRequest, val component.Value) bool {
				if val != nil {
					if _, ok := wasihttp.Scheme(val.(component.VariantValue)); !ok {
						return false
					}
				}
				req.scheme = val
				return true
			}},
		{"path-with-query", str, func(req *httpOutgoingRequest) component.Value { return req.path },
			func(req *httpOutgoingRequest, val component.Value) bool {
				if val != nil && !wasihttp.ValidPath(val.(string)) {
					return false
				}
				req.path = val
				return true
			}},
		{"authority", str, func(req *httpOutgoingRequest) component.Value { return req.authority },
			func(req *httpOutgoingRequest, val component.Value) bool {
				if val != nil && !wasihttp.ValidAuthority(val.(string)) {
					return false
				}
				req.authority = val
				return true
			}},
	} {
		opts = append(opts,
			h.bind("[method]outgoing-request."+a.name, []component.TypeRef{requestRef}, a.typ,
				func(_ context.Context, args []component.Value) ([]component.Value, error) {
					return []component.Value{a.get(h.requests.Get(args[0]))}, nil
				}),
			h.bind("[method]outgoing-request.set-"+a.name, []component.TypeRef{requestRef, a.typ}, unit,
				func(_ context.Context, args []component.Value) ([]component.Value, error) {
					return []component.Value{component.ResultValue{IsErr: !a.set(h.requests.Get(args[0]), args[1])}}, nil
				}))
	}
	opts = append(opts, h.requestOptions.Options(httpTypes, "request-options")...)
	opts = append(opts, h.bind("[constructor]request-options", nil, option, func(context.Context, []component.Value) ([]component.Value, error) {
		return h.requestOptions.Add(new(wasihttp.Timeouts))
	}))
	duration := t.Option(component.Prim("u64"))
	for index, name := range []string{"connect-timeout", "first-byte-timeout", "between-bytes-timeout"} {
		opts = append(opts,
			h.bind("[method]request-options."+name, []component.TypeRef{optionRef}, duration,
				func(_ context.Context, args []component.Value) ([]component.Value, error) {
					return []component.Value{h.requestOptions.Get(args[0])[index]}, nil
				}),
			h.bind("[method]request-options.set-"+name, []component.TypeRef{optionRef, duration}, unit,
				func(_ context.Context, args []component.Value) ([]component.Value, error) {
					h.requestOptions.Get(args[0])[index] = args[1]
					return wasihttp.OK(nil), nil
				}))
	}
	opts = append(opts, h.outgoing.Options(httpTypes, "outgoing-body")...)
	return append(opts,
		h.bind("[method]outgoing-body.write", []component.TypeRef{bodyRef}, t.Result(t.Own(outputStreamResource), component.TypeRef{}),
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				b := h.outgoing.Get(args[0])
				if b.opened {
					return []component.Value{component.ResultValue{IsErr: true}}, nil
				}
				handle, err := h.fs.addOwnedStream(outputStreamResource, &fileStream{httpOutput: b.output, onDrop: func() { b.streamOpen = false }})
				if err != nil {
					return []component.Value{component.ResultValue{IsErr: true}}, nil
				}
				b.opened, b.streamOpen = true, true
				return wasihttp.OK(handle), nil
			}),
		h.bind("[static]outgoing-body.finish", []component.TypeRef{body, t.Option(fields)}, h.status, h.finishOutgoing),
	)
}

func (h *httpHost) newOutgoingBody() (*httpOutgoingBody, uint32, error) {
	reader, writer := io.Pipe()
	out := &httpOutgoingBody{reader: reader, writer: writer, output: newOutput(writer)}
	handle, err := h.outgoing.AddOwned(out)
	if err != nil {
		_ = reader.Close()
		_ = writer.Close()
		return nil, 0, err
	}
	return out, handle, nil
}

func (h *httpHost) finishOutgoing(ctx context.Context, args []component.Value) ([]component.Value, error) {
	b := h.outgoing.Take(args[0].(uint32))
	if b.streamOpen {
		_ = b.writer.CloseWithError(io.ErrUnexpectedEOF)
		return nil, errors.New("wasi http: outgoing body still has a live output stream")
	}
	if args[1] != nil {
		b.trailers = h.fields.Take(args[1].(uint32))
		if b.upload != nil {
			if err := b.upload.SetTrailers(b.trailers); err != nil {
				_ = b.writer.CloseWithError(err)
				return wasihttp.Failure(wasihttp.ConfigurationError), nil
			}
		}
	}
	if err := b.output.WaitWritable(ctx); err != nil {
		_ = b.writer.CloseWithError(err)
		return wasihttp.Failure(wasihttp.TransportError(err)), nil
	}
	_ = b.writer.Close()
	return wasihttp.OK(nil), nil
}
