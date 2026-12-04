package p2

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/wasihttp"
	"github.com/wago-org/wasi/internal/wasiiface"
)

const (
	httpIncomingRequestTag  = 0x020028
	httpOutgoingResponseTag = 0x020029
	httpResponseOutTag      = 0x02002a
)

type httpIncomingRequest struct {
	request *http.Request
	body    *httpIncoming
}

type httpOutgoingResponse struct {
	status  uint32
	headers *wasihttp.Fields
	body    *httpOutgoingBody
}

type httpResponseOut struct {
	writer  http.ResponseWriter
	request *http.Request
	started bool
	done    chan error
}

// NewHTTPHandler adapts a Preview 2 wasi:http/incoming-handler export to
// net/http. Each request gets its own component instance.
func NewHTTPHandler(components component.Service, wasm []byte, cfg Config, opts ...component.Option) (http.Handler, error) {
	if components == nil {
		return nil, errors.New("wasi p2: nil component service")
	}
	exports, err := component.InterfaceExports(wasm)
	if err != nil {
		return nil, err
	}
	var handler string
	for _, export := range exports {
		if wasiiface.Matches(export.Interface, "wasi:http/incoming-handler@0.2") {
			if handler != "" {
				return nil, errors.New("wasi p2: multiple HTTP incoming-handler exports")
			}
			handler = export.Name
		}
	}
	if handler == "" {
		return nil, errors.New("wasi p2: component does not export wasi:http/incoming-handler")
	}
	return NewHTTPHandlerExport(components, wasm, handler, cfg, opts...)
}

// NewHTTPHandlerExport adapts the named wasi:http/incoming-handler instance
// export. Use NewHTTPHandler to discover the export from the component binary.
func NewHTTPHandlerExport(components component.Service, wasm []byte, handler string, cfg Config, opts ...component.Option) (http.Handler, error) {
	if components == nil {
		return nil, errors.New("wasi p2: nil component service")
	}
	if handler == "" {
		return nil, errors.New("wasi p2: missing HTTP incoming-handler export name")
	}
	handler += "#handle"
	wasm = append([]byte(nil), wasm...)
	cfg.Args = append([]string(nil), cfg.Args...)
	cfg.Env = append([]string(nil), cfg.Env...)
	cfg.Mounts = append([]Preopen(nil), cfg.Mounts...)
	opts = append([]component.Option(nil), opts...)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out := &httpResponseOut{writer: w, request: r}
		callCfg := cfg
		var host *httpHost
		callCfg.httpCapture = func(h *httpHost) { host = h }
		err := WithInstance(r.Context(), components, wasm, callCfg, func(in *component.Instance) error {
			request, err := host.addIncomingRequest(r)
			if err != nil {
				return err
			}
			response, err := host.outParams.AddOwned(out)
			if err != nil {
				return errors.Join(err, host.serverRequests.CloseOwned(request))
			}
			_, err = in.Invoke(r.Context(), handler, request, response)
			return err
		}, opts...)
		if out.done != nil {
			err = errors.Join(err, <-out.done)
		}
		if !out.started {
			http.Error(w, "component did not send a response", http.StatusBadGateway)
		} else if err != nil {
			panic(http.ErrAbortHandler)
		}
	}), nil
}

func (h *httpHost) addIncomingRequest(r *http.Request) (uint32, error) {
	body := r.Body
	if body == nil {
		body = http.NoBody
	}
	return h.serverRequests.AddOwned(&httpIncomingRequest{request: r, body: &httpIncoming{
		body: &asyncInput{r: httpBodyReader{body}}, trailer: func() http.Header { return r.Trailer }, close: body.Close,
	}})
}

func (h *httpHost) serverOptions() []component.Option {
	limit := h.s.limits.MaxNetworkHandles
	h.serverRequests = wasihttp.Resources[*httpIncomingRequest]{
		Tag: httpIncomingRequestTag, Limit: limit, Close: func(req *httpIncomingRequest) error {
			if req != nil && req.body != nil {
				return req.body.close()
			}
			return nil
		},
	}
	h.serverResponses = wasihttp.Resources[*httpOutgoingResponse]{
		Tag: httpOutgoingResponseTag, Limit: limit, Close: func(resp *httpOutgoingResponse) error {
			if resp != nil && resp.body != nil {
				return resp.body.reader.Close()
			}
			return nil
		},
	}
	h.outParams = wasihttp.Resources[*httpResponseOut]{Tag: httpResponseOutTag, Limit: limit}
	t := h.t
	req := t.Borrow(httpIncomingRequestTag)
	respOwn, resp := t.Own(httpOutgoingResponseTag), t.Borrow(httpOutgoingResponseTag)
	outOwn, out := t.Own(httpResponseOutTag), t.Borrow(httpResponseOutTag)
	field := t.Own(httpFieldsTag)
	method, scheme := wasihttp.MethodType(t), t.Option(wasihttp.SchemeType(t))
	str := t.Option(component.Prim("string"))
	code := component.Prim("u16")
	unit := t.Result(component.TypeRef{}, component.TypeRef{})
	options := h.serverRequests.Options(httpTypes, "incoming-request")
	options = append(options, h.serverResponses.Options(httpTypes, "outgoing-response")...)
	options = append(options, h.outParams.Options(httpTypes, "response-outparam")...)
	return append(options,
		h.bind("[method]incoming-request.method", []component.TypeRef{req}, method,
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				return []component.Value{wasihttp.MethodValue(h.serverRequests.Get(args[0]).request.Method)}, nil
			}),
		h.bind("[method]incoming-request.scheme", []component.TypeRef{req}, scheme,
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				r := h.serverRequests.Get(args[0]).request
				scheme := r.URL.Scheme
				if scheme == "" {
					scheme = "http"
					if r.TLS != nil {
						scheme = "https"
					}
				}
				return []component.Value{wasihttp.SchemeValue(scheme)}, nil
			}),
		h.bind("[method]incoming-request.authority", []component.TypeRef{req}, str,
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				return []component.Value{optionalString(h.serverRequests.Get(args[0]).request.Host)}, nil
			}),
		h.bind("[method]incoming-request.path-with-query", []component.TypeRef{req}, str,
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				return []component.Value{optionalString(h.serverRequests.Get(args[0]).request.URL.RequestURI())}, nil
			}),
		h.bind("[method]incoming-request.headers", []component.TypeRef{req}, field,
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				return h.fields.Add(wasihttp.FromHTTP(h.serverRequests.Get(args[0]).request.Header))
			}),
		h.bind("[method]incoming-request.consume", []component.TypeRef{req}, t.Result(t.Own(httpIncomingBodyTag), component.TypeRef{}),
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				request := h.serverRequests.Get(args[0])
				if request.body == nil {
					return []component.Value{component.ResultValue{IsErr: true}}, nil
				}
				handle, err := h.incoming.AddOwned(request.body)
				if err != nil {
					return []component.Value{component.ResultValue{IsErr: true}}, nil
				}
				request.body = nil
				return wasihttp.OK(handle), nil
			}),
		h.bind("[constructor]outgoing-response", []component.TypeRef{field}, respOwn,
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				headers := h.fields.Take(args[0].(uint32))
				headers.Immutable = true
				return h.serverResponses.Add(&httpOutgoingResponse{status: 200, headers: headers})
			}),
		h.bind("[method]outgoing-response.status-code", []component.TypeRef{resp}, code,
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				return []component.Value{h.serverResponses.Get(args[0]).status}, nil
			}),
		h.bind("[method]outgoing-response.set-status-code", []component.TypeRef{resp, code}, unit,
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				status := args[1].(uint32)
				if status < 100 || status > 999 {
					return []component.Value{component.ResultValue{IsErr: true}}, nil
				}
				h.serverResponses.Get(args[0]).status = status
				return wasihttp.OK(nil), nil
			}),
		h.bind("[method]outgoing-response.headers", []component.TypeRef{resp}, field,
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				return h.fields.Add(h.serverResponses.Get(args[0]).headers)
			}),
		h.bind("[method]outgoing-response.body", []component.TypeRef{resp}, t.Result(t.Own(httpOutgoingBodyTag), component.TypeRef{}),
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				response := h.serverResponses.Get(args[0])
				if response.body != nil {
					return []component.Value{component.ResultValue{IsErr: true}}, nil
				}
				body, handle, err := h.newOutgoingBody()
				if err != nil {
					return nil, err
				}
				response.body = body
				return wasihttp.OK(handle), nil
			}),
		h.bind("[method]response-outparam.send-informational", []component.TypeRef{out, code, field}, h.status,
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				out := h.outParams.Get(args[0])
				status := args[1].(uint32)
				fields := h.fields.Take(args[2].(uint32))
				if status < 100 || status > 199 || status == http.StatusSwitchingProtocols {
					return wasihttp.Failure(wasihttp.ProtocolError), nil
				}
				header := out.writer.Header()
				previous := header.Clone()
				copyHTTPHeaders(header, fields.HTTP())
				out.writer.WriteHeader(int(status))
				clear(header)
				copyHTTPHeaders(header, previous)
				return wasihttp.OK(nil), nil
			}),
		h.bind("[static]response-outparam.set", []component.TypeRef{outOwn, t.Result(respOwn, h.code)}, component.TypeRef{},
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				out := h.outParams.Take(args[0].(uint32))
				result := args[1].(component.ResultValue)
				if result.IsErr {
					return nil, nil
				}
				response := h.serverResponses.Take(result.Payload.(uint32))
				return nil, out.send(response)
			}),
	)
}

func optionalString(value string) component.Value {
	if value == "" {
		return nil
	}
	return value
}

func copyHTTPHeaders(dst, src http.Header) {
	for name, values := range src {
		dst[name] = append(dst[name], values...)
	}
}

func (out *httpResponseOut) send(response *httpOutgoingResponse) error {
	if response.status < 200 {
		if response.body != nil {
			_ = response.body.reader.Close()
		}
		return fmt.Errorf("wasi http: invalid final response status %d", response.status)
	}
	if response.body != nil {
		wasihttp.EnableFullDuplex(out.writer)
	}
	copyHTTPHeaders(out.writer.Header(), response.headers.HTTP())
	out.writer.WriteHeader(int(response.status))
	out.started = true
	if response.body == nil {
		return nil
	}
	out.done = make(chan error, 1)
	body := response.body
	go func() {
		defer body.reader.Close()
		stop := context.AfterFunc(out.request.Context(), func() { _ = body.reader.Close() })
		defer stop()
		_, err := io.Copy(out.writer, body.reader)
		if err == nil && body.trailers != nil {
			for name, values := range body.trailers.HTTP() {
				out.writer.Header()[http.TrailerPrefix+name] = values
			}
		}
		out.done <- err
	}()
	return nil
}
