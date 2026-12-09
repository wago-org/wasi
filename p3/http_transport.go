package p3

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/streamio"
	"github.com/wago-org/wasi/internal/wasihttp"
)

type transportBody struct {
	io.ReadCloser
	cancel context.CancelFunc
	once   sync.Once
	err    error
}

func (b *transportBody) Close() error {
	b.once.Do(func() {
		b.cancel()
		b.err = b.ReadCloser.Close()
	})
	return b.err
}

type forwardedBody struct {
	io.ReadCloser
	source func() http.Header
	target http.Header
}

func (b forwardedBody) Read(dst []byte) (int, error) {
	n, err := b.ReadCloser.Read(dst)
	if errors.Is(err, io.EOF) {
		for name, values := range b.source() {
			if _, ok := b.target[name]; ok {
				b.target[name] = values
			}
		}
	}
	return n, err
}

func (h *httpHost) sendOption(iface, member string, transport http.RoundTripper) component.Option {
	t := h.t
	desc := t.AsyncFunc([]component.TypeRef{t.Own(httpRequestTag)}, t.Result(t.Own(httpResponseTag), h.code))
	syncSend := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		req := h.requests.Take(args[0].(uint32))
		code := uint32(wasihttp.ConfigurationError)
		if transport == nil {
			code = wasihttp.RequestDenied
		}
		req.reject(httpError(code))
		return wasihttp.Failure(code), nil
	}
	send := func(ctx context.Context, args []component.Value, async *component.AsyncCall) error {
		if transport == nil || !async.CanDefer() {
			values, err := syncSend(ctx, args)
			if err != nil {
				return err
			}
			return async.Resolve(values)
		}
		req := h.requests.Take(args[0].(uint32))
		call := async.HostCall(ctx)
		requestCtx, cancel := context.WithCancel(call)
		request, err := req.outbound(requestCtx, iface == httpHandler)
		if err != nil {
			cancel()
			req.reject(httpError(wasihttp.RequestURIInvalid))
			return async.Resolve(wasihttp.Failure(wasihttp.RequestURIInvalid))
		}
		var stopWrite func() bool
		// These flags are updated by the instance scheduler. Completing the
		// body stream alone does not mean the request reached the transport.
		var uploaded, transmitted, finished bool
		markSent := func(result component.ResultValue) {
			if req.content != nil && !finished && (result.IsErr || uploaded && transmitted) {
				finished = true
				req.content.finish(result)
			}
		}
		if req.content != nil {
			reader, writer := io.Pipe()
			upload := wasihttp.NewUpload(reader, request.Trailer)
			request.Body = upload
			stopWrite = context.AfterFunc(requestCtx, func() { _ = writer.CloseWithError(requestCtx.Err()) })
			trace := &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
				if info.Err == nil {
					_ = call.Post(func() error {
						transmitted = true
						markSent(component.ResultValue{})
						return nil
					})
				}
			}}
			request = request.WithContext(httptrace.WithClientTrace(request.Context(), trace))
			h.writeContent(call, req.content, writer, upload.SetTrailers, func(result component.ResultValue) {
				uploaded = !result.IsErr
				markSent(result)
			})
		} else {
			body := req.received.Body
			request.ContentLength = req.received.ContentLength
			if source := req.trailers(); len(source) != 0 {
				if request.Trailer == nil {
					request.Trailer = make(http.Header, len(source))
				}
				for name := range source {
					request.Trailer[name] = nil
				}
				request.ContentLength = -1
				body = forwardedBody{body, req.trailers, request.Trailer}
			}
			request.Body = body
			stopWrite = context.AfterFunc(requestCtx, func() { _ = body.Close() })
		}
		async.OnCancel(func() {
			markSent(httpError(wasihttp.ConnectionTerminated))
			cancel()
			_ = async.ResolveCancelled()
		})
		go func() {
			var timers *wasihttp.RequestDeadlines
			if req.options != nil {
				request, timers = req.options.timeouts.Start(request)
			}
			response, err := transport.RoundTrip(request)
			err = timers.EndConnect(err)
			if err != nil {
				code := wasihttp.TransportError(err)
				_ = call.Post(func() error {
					markSent(httpError(code))
					return nil
				})
				cancel()
				if response != nil && response.Body != nil {
					_ = response.Body.Close()
				}
				if ctx.Err() == nil {
					_ = async.Resolve(wasihttp.Failure(code))
				}
				return
			}
			if response == nil || response.StatusCode < 100 || response.StatusCode > 599 {
				_ = call.Post(func() error {
					markSent(httpError(wasihttp.ProtocolError))
					return nil
				})
				cancel()
				if response != nil && response.Body != nil {
					_ = response.Body.Close()
				}
				_ = async.Resolve(wasihttp.Failure(wasihttp.ProtocolError))
				return
			}
			if response.Body == nil {
				response.Body = http.NoBody
			}
			var stopAfter func() bool
			body := &transportBody{ReadCloser: timers.Body(response.Body), cancel: func() {
				if stopAfter != nil {
					stopAfter()
				}
				stopWrite()
				cancel()
			}}
			stopAfter = context.AfterFunc(requestCtx, func() { _ = body.Close() })
			response.Body = body
			if err := call.Post(func() error {
				transmitted = true
				markSent(component.ResultValue{})
				if requestCtx.Err() != nil {
					_ = response.Body.Close()
					return nil
				}
				resp := &httpResponse{
					headers: wasihttp.FromHTTP(response.Header), received: response, status: uint32(response.StatusCode),
				}
				handle, err := h.responses.AddOwned(resp)
				if err != nil {
					_ = response.Body.Close()
					return async.Resolve(wasihttp.Failure(wasihttp.InternalError))
				}
				if err := async.Resolve(wasihttp.OK(handle)); err != nil {
					_ = h.responses.CloseOwned(handle)
				}
				return nil
			}); err != nil {
				_ = response.Body.Close()
			}
		}()
		return nil
	}
	return component.WithImportModes(iface, member, syncSend, send, desc, t.Resolver())
}

func (r *httpRequest) outbound(ctx context.Context, forwarding bool) (*http.Request, error) {
	var scheme string
	if s, ok := r.scheme.(component.VariantValue); ok {
		scheme, _ = wasihttp.Scheme(s)
	}
	authority, _ := r.authority.(string)
	path, _ := r.path.(string)
	if path != "*" && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	method, _ := wasihttp.Method(r.method)
	if forwarding {
		return wasihttp.NewForwardedRequest(ctx, method, scheme, authority, path, r.headers)
	}
	return wasihttp.NewRequest(ctx, method, scheme, authority, path, r.headers)
}

func (h *httpHost) writeContent(call component.HostCall, content *httpContent, pipe *io.PipeWriter, setTrailers func(*wasihttp.Fields) error, sent func(component.ResultValue)) {
	fail := func(result component.ResultValue) {
		_ = pipe.CloseWithError(errors.New("wasi http: request body failed"))
		sent(result)
	}
	finishBody := func(err error) {
		if err != nil {
			content.trailers.Close()
			fail(httpError(wasihttp.ConnectionTerminated))
			return
		}
		content.trailers.Get(func(state component.CopyResult, val component.Value) {
			content.trailers.Close()
			if state != component.CopyCompleted {
				fail(httpError(wasihttp.ConnectionTerminated))
				return
			}
			result := val.(component.ResultValue)
			if result.IsErr {
				fail(result)
				return
			}
			if result.Payload != nil {
				fields := h.fields.Take(result.Payload.(uint32))
				if err := setTrailers(fields); err != nil {
					fail(httpError(wasihttp.ConfigurationError))
					return
				}
			}
			_ = pipe.Close()
			sent(component.ResultValue{})
		})
	}
	if content.stream == nil {
		finishBody(nil)
		return
	}
	streamio.Write(call, content.stream, streamio.ChunkSize, func(_ context.Context, data []byte) error {
		return streamio.WriteAll(pipe, data)
	}, nil, finishBody)
}

func (h *httpHost) consume(call component.HostCall, result *component.FutureReader, content *httpContent, received *http.Response, trailers func() http.Header) ([]component.Value, error) {
	cleanupOnErr := func() {
		if received != nil {
			_ = received.Body.Close()
		}
		if content != nil {
			content.reject(httpError(wasihttp.ConfigurationError))
		}
		result.Close()
	}
	if !call.CanPost() {
		cleanupOnErr()
		return nil, errors.New("wasi p3: HTTP body consumption requires an asynchronous export")
	}
	resolve := h.t.Resolver()
	future, completion, err := call.Instance.NewFutureWithResolver(resolve(*h.trailers.TypeIndex), resolve)
	if err != nil {
		cleanupOnErr()
		return nil, err
	}
	writer, body, err := call.Instance.NewStream(component.PrimitiveDesc{Prim: "u8"})
	if err != nil {
		future.Close()
		cleanupOnErr()
		return nil, err
	}
	finish := func(out component.ResultValue) {
		future.Set(out, func(state component.CopyResult) {
			if state != component.CopyCompleted && !out.IsErr && out.Payload != nil {
				h.fields.Take(out.Payload.(uint32))
			}
			future.Close()
		})
	}
	if received != nil {
		closeBody := sync.OnceValue(received.Body.Close)
		result.Get(func(state component.CopyResult, value component.Value) {
			result.Close()
			if state == component.CopyCompleted && value.(component.ResultValue).IsErr {
				_ = closeBody()
			}
		})
		streamio.ReadInterruptible(call, writer, streamio.ChunkSize, received.Body.Read, closeBody, func(err error) {
			if err != nil {
				finish(httpError(wasihttp.ResponseReadError(err)))
				return
			}
			var out component.ResultValue
			if trailers := trailers(); len(trailers) != 0 {
				rep, err := h.fields.AddRep(wasihttp.FromHTTP(trailers))
				if err != nil {
					finish(httpError(wasihttp.InternalError))
					return
				}
				out.Payload = rep
			}
			finish(out)
		})
	} else {
		h.relayBody(call, writer, result, content, finish)
	}
	return []component.Value{[]component.Value{body, completion}}, nil
}

func (h *httpHost) relayBody(call component.HostCall, writer *component.StreamWriter, result *component.FutureReader, content *httpContent, finish func(component.ResultValue)) {
	reader, pipe := io.Pipe()
	result.Get(func(state component.CopyResult, value component.Value) {
		result.Close()
		if state == component.CopyCompleted && value.(component.ResultValue).IsErr {
			_ = reader.CloseWithError(errors.New("wasi http: receiver rejected body"))
		}
	})
	completion := make(chan component.ResultValue, 1)
	writeDone := func(out component.ResultValue) {
		completion <- out
		_ = pipe.Close()
	}
	finishWrite := func(err error) {
		if err != nil {
			content.trailers.Close()
			writeDone(httpError(wasihttp.ConnectionTerminated))
			return
		}
		content.trailers.Get(func(state component.CopyResult, value component.Value) {
			content.trailers.Close()
			if state != component.CopyCompleted {
				writeDone(httpError(wasihttp.ConnectionTerminated))
				return
			}
			writeDone(value.(component.ResultValue))
		})
	}
	streamio.ReadInterruptible(call, writer, streamio.ChunkSize, reader.Read, reader.Close, func(err error) {
		select {
		case out := <-completion:
			sent := out
			if !sent.IsErr {
				sent.Payload = nil
			}
			content.finish(sent)
			finish(out)
		default:
			out := httpError(wasihttp.ConnectionTerminated)
			content.finish(out)
			finish(out)
		}
	})
	if content.stream == nil {
		finishWrite(nil)
		return
	}
	streamio.Write(call, content.stream, streamio.ChunkSize, func(_ context.Context, data []byte) error {
		return streamio.WriteAll(pipe, data)
	}, nil, finishWrite)
}
