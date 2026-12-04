package p3

import (
	"context"
	"net/http"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/wasihttp"
)

const (
	httpTypes       = "wasi:http/types" + version
	httpClient      = "wasi:http/client" + version
	httpHandler     = "wasi:http/handler" + version
	httpFieldsTag   = 0x030010
	httpRequestTag  = 0x030011
	httpOptionsTag  = 0x030012
	httpResponseTag = 0x030013
)

type httpContent struct {
	stream   *component.StreamReader
	trailers *component.FutureReader
	sent     *component.FutureWriter
}

func (c *httpContent) finish(result component.ResultValue) {
	c.sent.Set(result, func(component.CopyResult) { c.sent.Close() })
}

func (c *httpContent) reject(result component.ResultValue) {
	if c.stream != nil {
		c.stream.Close()
	}
	c.trailers.Close()
	c.finish(result)
}

type httpRequest struct {
	headers   *wasihttp.Fields
	content   *httpContent
	received  *http.Response
	trailers  func() http.Header
	options   *httpRequestOptions
	method    component.VariantValue
	scheme    component.Value
	authority component.Value
	path      component.Value
}

type httpResponse struct {
	headers  *wasihttp.Fields
	content  *httpContent
	received *http.Response
	status   uint32
}

type httpRequestOptions struct {
	immutable bool
	timeouts  wasihttp.Timeouts
}

type httpHost struct {
	fields        wasihttp.Resources[*wasihttp.Fields]
	requests      wasihttp.Resources[*httpRequest]
	options       wasihttp.Resources[*httpRequestOptions]
	responses     wasihttp.Resources[*httpResponse]
	t             *component.TypeTable
	code          component.TypeRef
	status        component.TypeRef
	sent          component.TypeRef
	body          component.TypeRef
	trailers      component.TypeRef
	trailerFuture component.TypeRef
}

func httpOptions(transport, next http.RoundTripper, limit uint32) (*httpHost, []component.Option) {
	h := &httpHost{
		fields: wasihttp.Resources[*wasihttp.Fields]{Tag: httpFieldsTag, Limit: limit},
		requests: wasihttp.Resources[*httpRequest]{Tag: httpRequestTag, Limit: limit, Close: func(req *httpRequest) error {
			if req != nil {
				req.reject(httpError(wasihttp.ConnectionTerminated))
			}
			return nil
		}},
		options: wasihttp.Resources[*httpRequestOptions]{Tag: httpOptionsTag, Limit: limit},
		responses: wasihttp.Resources[*httpResponse]{Tag: httpResponseTag, Limit: limit, Close: func(resp *httpResponse) error {
			if resp == nil {
				return nil
			}
			if resp.content != nil {
				resp.content.reject(httpError(wasihttp.ConnectionTerminated))
			}
			if resp.received != nil {
				_ = resp.received.Body.Close()
			}
			return nil
		}},
		t: component.NewTypeTable(),
	}
	h.code = wasihttp.ErrorType(h.t)
	h.status = h.t.Result(component.TypeRef{}, h.code)
	h.sent = h.t.Future(h.status)
	h.body = h.t.Stream(component.Prim("u8"))
	h.trailers = h.t.Result(h.t.Option(h.t.Own(httpFieldsTag)), h.code)
	h.trailerFuture = h.t.Future(h.trailers)
	options := wasihttp.FieldsOptions(httpTypes, &h.fields, true)
	options = append(options, h.requestOptions()...)
	options = append(options, h.responseOptions()...)
	options = append(options, h.timeoutOptions()...)
	return h, append(options, h.sendOption(httpClient, "send", transport), h.sendOption(httpHandler, "handle", next))
}

func (r *httpRequest) reject(result component.ResultValue) {
	if r.content != nil {
		r.content.reject(result)
	}
	if r.received != nil {
		_ = r.received.Body.Close()
	}
}

func httpError(code uint32) component.ResultValue {
	return component.ResultValue{IsErr: true, Payload: component.VariantValue{Disc: code}}
}

func (h *httpHost) bind(name string, params []component.TypeRef, result component.TypeRef, fn component.HostFunc) component.Option {
	return wasihttp.Bind(h.t, httpTypes, name, params, result, fn)
}

func (h *httpHost) bindInstance(name string, params []component.TypeRef, result component.TypeRef, fn component.InstanceHostFunc) component.Option {
	return component.WithInstanceImport(httpTypes, name, fn, h.t.Func(params, result), h.t.Resolver())
}

func (h *httpHost) takeContent(call component.HostCall, args []component.Value) (*wasihttp.Fields, *httpContent, component.Value, error) {
	headers := h.fields.Take(args[0].(uint32))
	headers.Immutable = true
	resolve := h.t.Resolver()
	sent, value, err := call.Instance.NewFutureWithResolver(resolve(*h.status.TypeIndex), resolve)
	if err != nil {
		return nil, nil, nil, err
	}
	body, _ := args[1].(*component.StreamReader)
	return headers, &httpContent{stream: body, trailers: args[2].(*component.FutureReader), sent: sent}, value, nil
}

func (h *httpHost) requestOptions() []component.Option {
	t := h.t
	own, borrow := t.Own(httpRequestTag), t.Borrow(httpRequestTag)
	fields, options := t.Own(httpFieldsTag), t.Option(t.Own(httpOptionsTag))
	method, scheme := wasihttp.MethodType(t), t.Option(wasihttp.SchemeType(t))
	str := t.Option(component.Prim("string"))
	status := t.Result(component.TypeRef{}, component.TypeRef{})
	type attribute struct {
		name  string
		typ   component.TypeRef
		read  func(*httpRequest) component.Value
		write func(*httpRequest, component.Value) bool
	}
	attrs := []attribute{
		{"method", method, func(r *httpRequest) component.Value { return r.method },
			func(r *httpRequest, v component.Value) bool {
				m := v.(component.VariantValue)
				name, ok := wasihttp.Method(m)
				if ok {
					r.method = wasihttp.MethodValue(name)
				}
				return ok
			}},
		{"scheme", scheme, func(r *httpRequest) component.Value { return r.scheme },
			func(r *httpRequest, v component.Value) bool {
				if v != nil {
					name, ok := wasihttp.Scheme(v.(component.VariantValue))
					if !ok {
						return false
					}
					if name == "http" || name == "https" {
						v = wasihttp.SchemeValue(name)
					}
				}
				r.scheme = v
				return true
			}},
		{"authority", str, func(r *httpRequest) component.Value { return r.authority },
			func(r *httpRequest, v component.Value) bool {
				if v != nil && !wasihttp.ValidURIAuthority(v.(string)) {
					return false
				}
				r.authority = v
				return true
			}},
		{"path-with-query", str, func(r *httpRequest) component.Value { return r.path },
			func(r *httpRequest, v component.Value) bool {
				if v != nil {
					path := v.(string)
					if !wasihttp.ValidPathAndQuery(path) {
						return false
					}
					if path == "" {
						v = "/"
					}
				}
				r.path = v
				return true
			}},
	}
	opts := append(h.requests.Options(httpTypes, "request"),
		h.bindInstance("[static]request.new", []component.TypeRef{fields, t.Option(h.body), h.trailerFuture, options}, t.Tuple(own, h.sent),
			func(call component.HostCall, args []component.Value) ([]component.Value, error) {
				headers, content, sent, err := h.takeContent(call, args)
				if err != nil {
					return nil, err
				}
				req := &httpRequest{headers: headers, content: content}
				if args[3] != nil {
					req.options = h.options.Take(args[3].(uint32))
					req.options.immutable = true
				}
				handle, err := h.requests.AddOwned(req)
				if err != nil {
					content.reject(httpError(wasihttp.InternalError))
					return nil, err
				}
				return []component.Value{[]component.Value{handle, sent}}, nil
			}),
		h.bind("[method]request.get-options", []component.TypeRef{borrow}, options, func(_ context.Context, args []component.Value) ([]component.Value, error) {
			if options := h.requests.Get(args[0]).options; options != nil {
				handle, err := h.options.AddOwned(options)
				if err != nil {
					return nil, err
				}
				return []component.Value{handle}, nil
			}
			return []component.Value{nil}, nil
		}),
		h.bind("[method]request.get-headers", []component.TypeRef{borrow}, fields, func(_ context.Context, args []component.Value) ([]component.Value, error) {
			return h.fields.Add(h.requests.Get(args[0]).headers)
		}),
		h.bindInstance("[static]request.consume-body", []component.TypeRef{own, h.sent}, t.Tuple(h.body, h.trailerFuture),
			func(call component.HostCall, args []component.Value) ([]component.Value, error) {
				req := h.requests.Take(args[0].(uint32))
				return h.consume(call, args[1].(*component.FutureReader), req.content, req.received, req.trailers)
			}),
	)
	for _, attr := range attrs {
		opts = append(opts,
			h.bind("[method]request.get-"+attr.name, []component.TypeRef{borrow}, attr.typ, func(_ context.Context, args []component.Value) ([]component.Value, error) {
				return []component.Value{attr.read(h.requests.Get(args[0]))}, nil
			}),
			h.bind("[method]request.set-"+attr.name, []component.TypeRef{borrow, attr.typ}, status, func(_ context.Context, args []component.Value) ([]component.Value, error) {
				return []component.Value{component.ResultValue{IsErr: !attr.write(h.requests.Get(args[0]), args[1])}}, nil
			}),
		)
	}
	return opts
}

func (h *httpHost) timeoutOptions() []component.Option {
	t := h.t
	own, borrow := t.Own(httpOptionsTag), t.Borrow(httpOptionsTag)
	duration := t.Option(component.Prim("u64"))
	code := t.Variant(component.VariantCaseSpec{Name: "not-supported"},
		component.VariantCaseSpec{Name: "immutable"},
		component.VariantCaseSpec{Name: "other", Type: t.Option(component.Prim("string"))})
	status := t.Result(component.TypeRef{}, code)
	options := append(h.options.Options(httpTypes, "request-options"),
		h.bind("[constructor]request-options", nil, own, func(context.Context, []component.Value) ([]component.Value, error) {
			return h.options.Add(&httpRequestOptions{})
		}),
		h.bind("[method]request-options.clone", []component.TypeRef{borrow}, own, func(_ context.Context, args []component.Value) ([]component.Value, error) {
			return h.options.Add(&httpRequestOptions{timeouts: h.options.Get(args[0]).timeouts})
		}),
	)
	for index, name := range []string{"connect-timeout", "first-byte-timeout", "between-bytes-timeout"} {
		options = append(options,
			h.bind("[method]request-options.get-"+name, []component.TypeRef{borrow}, duration,
				func(_ context.Context, args []component.Value) ([]component.Value, error) {
					return []component.Value{h.options.Get(args[0]).timeouts[index]}, nil
				}),
			h.bind("[method]request-options.set-"+name, []component.TypeRef{borrow, duration}, status,
				func(_ context.Context, args []component.Value) ([]component.Value, error) {
					config := h.options.Get(args[0])
					if config.immutable {
						return wasihttp.Failure(1), nil
					}
					config.timeouts[index] = args[1]
					return wasihttp.OK(nil), nil
				}),
		)
	}
	return options
}

func (h *httpHost) responseOptions() []component.Option {
	t := h.t
	own, borrow := t.Own(httpResponseTag), t.Borrow(httpResponseTag)
	fields, statusCode := t.Own(httpFieldsTag), component.Prim("u16")
	status := t.Result(component.TypeRef{}, component.TypeRef{})
	return append(h.responses.Options(httpTypes, "response"),
		h.bindInstance("[static]response.new", []component.TypeRef{fields, t.Option(h.body), h.trailerFuture}, t.Tuple(own, h.sent),
			func(call component.HostCall, args []component.Value) ([]component.Value, error) {
				headers, content, sent, err := h.takeContent(call, args)
				if err != nil {
					return nil, err
				}
				handle, err := h.responses.AddOwned(&httpResponse{headers: headers, content: content, status: 200})
				if err != nil {
					content.reject(httpError(wasihttp.InternalError))
					return nil, err
				}
				return []component.Value{[]component.Value{handle, sent}}, nil
			}),
		h.bind("[method]response.get-status-code", []component.TypeRef{borrow}, statusCode,
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				return []component.Value{h.responses.Get(args[0]).status}, nil
			}),
		h.bind("[method]response.set-status-code", []component.TypeRef{borrow, statusCode}, status,
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				code := args[1].(uint32)
				if code < 100 || code > 599 {
					return []component.Value{component.ResultValue{IsErr: true}}, nil
				}
				h.responses.Get(args[0]).status = code
				return wasihttp.OK(nil), nil
			}),
		h.bind("[method]response.get-headers", []component.TypeRef{borrow}, fields,
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				return h.fields.Add(h.responses.Get(args[0]).headers)
			}),
		h.bindInstance("[static]response.consume-body", []component.TypeRef{own, h.sent}, t.Tuple(h.body, h.trailerFuture),
			func(call component.HostCall, args []component.Value) ([]component.Value, error) {
				resp := h.responses.Take(args[0].(uint32))
				return h.consume(call, args[1].(*component.FutureReader), resp.content, resp.received, func() http.Header {
					return resp.received.Trailer
				})
			}),
	)
}
