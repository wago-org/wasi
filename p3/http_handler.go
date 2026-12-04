package p3

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/commandconfig"
	"github.com/wago-org/wasi/internal/wasihttp"
	"github.com/wago-org/wasi/internal/wasiiface"
)

type responseConsumer struct {
	writer  http.ResponseWriter
	started bool
	done    chan struct{}
}

// NewHTTPHandler adapts a Preview 3 wasi:http/handler export to net/http.
// Each request gets a component instance, with its scheduler active until
// the response body finishes.
func NewHTTPHandler(components component.Service, wasm []byte, cfg Config, opts ...component.Option) (http.Handler, error) {
	if components == nil {
		return nil, errors.New("wasi p3: nil component service")
	}
	exports, err := component.InterfaceExports(wasm)
	if err != nil {
		return nil, err
	}
	var handler string
	for _, export := range exports {
		if wasiiface.Matches(export.Interface, "wasi:http/handler@0.3") {
			if handler != "" {
				return nil, errors.New("wasi p3: multiple HTTP handler exports")
			}
			handler = export.Name
		}
	}
	if handler == "" {
		return nil, errors.New("wasi p3: component does not export wasi:http/handler")
	}
	return NewHTTPHandlerExport(components, wasm, handler, cfg, opts...)
}

// NewHTTPHandlerExport adapts the named wasi:http/handler instance export.
// Use NewHTTPHandler to discover the export from the component binary.
func NewHTTPHandlerExport(components component.Service, wasm []byte, handler string, cfg Config, opts ...component.Option) (http.Handler, error) {
	if components == nil {
		return nil, errors.New("wasi p3: nil component service")
	}
	if handler == "" {
		return nil, errors.New("wasi p3: missing HTTP handler export name")
	}
	handler += "#handle"
	wasm = append([]byte(nil), wasm...)
	cfg.Args = append([]string(nil), cfg.Args...)
	cfg.Env = append([]string(nil), cfg.Env...)
	cfg.Mounts = append([]Preopen(nil), cfg.Mounts...)
	opts = append([]component.Option(nil), opts...)
	cfg.Stdout, cfg.Stderr = commandconfig.OutputPair(cfg.Stdout, cfg.Stderr)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		callCfg := cfg
		var host *httpHost
		callCfg.httpCapture = func(h *httpHost) { host = h }
		out := &responseConsumer{writer: w}
		err := WithInstance(req.Context(), components, wasm, callCfg, func(in *component.Instance) error {
			request, err := host.addHTTPRequest(req)
			if err != nil {
				return err
			}
			return in.InvokeWithResult(req.Context(), handler, func(call component.HostCall, result []component.Value, complete func(error)) {
				if len(result) != 1 {
					complete(errors.New("wasi p3: unexpected HTTP handler result"))
					return
				}
				status, ok := result[0].(component.ResultValue)
				if !ok || status.IsErr {
					complete(errors.New("wasi p3: HTTP handler returned an error"))
					return
				}
				guestHandle, ok := status.Payload.(uint32)
				if !ok {
					complete(errors.New("wasi p3: HTTP handler did not return a response"))
					return
				}
				rep, err := in.Resources().TakeOwn(httpResponseTag, guestHandle)
				if err != nil {
					complete(err)
					return
				}
				out.consume(call, host, host.responses.Take(rep), complete)
			}, request)
		}, opts...)
		if out.done != nil {
			<-out.done
		}
		if !out.started {
			http.Error(w, "component did not send a response", http.StatusBadGateway)
		} else if err != nil {
			panic(http.ErrAbortHandler)
		}
	}), nil
}

func (h *httpHost) addHTTPRequest(req *http.Request) (uint32, error) {
	body := req.Body
	if body == nil {
		body = http.NoBody
	}
	scheme := req.URL.Scheme
	if scheme == "" {
		scheme = "http"
		if req.TLS != nil {
			scheme = "https"
		}
	}
	info := &httpRequest{
		received: &http.Response{Body: body, ContentLength: req.ContentLength}, trailers: func() http.Header { return req.Trailer },
		headers: wasihttp.FromHTTP(req.Header), method: wasihttp.MethodValue(req.Method), scheme: wasihttp.SchemeValue(scheme),
	}
	if req.Host != "" {
		info.authority = req.Host
	}
	if path := req.URL.RequestURI(); path != "" {
		info.path = path
	}
	return h.requests.AddOwned(info)
}

func (out *responseConsumer) consume(call component.HostCall, host *httpHost, response *httpResponse, complete func(error)) {
	if response == nil {
		complete(errors.New("wasi p3: invalid HTTP response handle"))
		return
	}
	if response.status < 200 || response.status > 999 {
		if response.content != nil {
			response.content.reject(httpError(wasihttp.ProtocolError))
		}
		if response.received != nil {
			_ = response.received.Body.Close()
		}
		complete(fmt.Errorf("wasi p3: invalid final response status %d", response.status))
		return
	}
	wasihttp.EnableFullDuplex(out.writer)
	for name, values := range response.headers.HTTP() {
		for _, value := range values {
			out.writer.Header().Add(name, value)
		}
	}
	out.writer.WriteHeader(int(response.status))
	out.started = true
	var reader io.ReadCloser
	var trailers func() http.Header
	if response.received != nil {
		reader = response.received.Body
		trailers = func() http.Header { return response.received.Trailer }
	} else {
		pipeReader, pipeWriter := io.Pipe()
		var receivedTrailers http.Header
		reader = pipeReader
		trailers = func() http.Header { return receivedTrailers }
		host.writeContent(call, response.content, pipeWriter, func(fields *wasihttp.Fields) error {
			receivedTrailers = fields.HTTP()
			return nil
		}, response.content.finish)
	}
	out.done = make(chan struct{})
	go func() {
		defer close(out.done)
		defer reader.Close()
		stop := context.AfterFunc(call, func() { _ = reader.Close() })
		defer stop()
		_, err := io.Copy(out.writer, reader)
		if err == nil {
			for name, values := range trailers() {
				out.writer.Header()[http.TrailerPrefix+name] = values
			}
		}
		complete(err)
	}()
}
