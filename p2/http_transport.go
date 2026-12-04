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

type httpBodyReadError struct{ error }

func (e httpBodyReadError) Unwrap() error { return e.error }

type httpBodyReader struct{ io.Reader }

func (r httpBodyReader) Read(dst []byte) (int, error) {
	n, err := r.Reader.Read(dst)
	if err != nil && !errors.Is(err, io.EOF) {
		err = httpBodyReadError{err}
	}
	return n, err
}

func (h *httpHost) sendOption() component.Option {
	t := h.t
	return wasihttp.Bind(t, httpOutgoing, "handle",
		[]component.TypeRef{t.Own(httpRequestTag), t.Option(t.Own(httpRequestOptionsTag))},
		t.Result(t.Own(httpResponseFutureTag), h.code), h.send)
}

func (h *httpHost) send(ctx context.Context, args []component.Value) ([]component.Value, error) {
	req := h.requests.Take(args[0].(uint32))
	var options *wasihttp.Timeouts
	if args[1] != nil {
		options = h.requestOptions.Take(args[1].(uint32))
	}
	reject := func(code uint32) ([]component.Value, error) {
		if req.body != nil {
			_ = req.body.reader.Close()
		}
		return wasihttp.Failure(code), nil
	}
	if h.transport == nil {
		return reject(wasihttp.RequestDenied)
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	method, _ := wasihttp.Method(req.method)
	var scheme string
	if s, ok := req.scheme.(component.VariantValue); ok {
		scheme, _ = wasihttp.Scheme(s)
	}
	authority, _ := req.authority.(string)
	path, _ := req.path.(string)
	request, err := wasihttp.NewRequest(ctx, method, scheme, authority, path, req.headers)
	if err != nil {
		cancel()
		return reject(wasihttp.RequestURIInvalid)
	}
	if req.body == nil && request.ContentLength > 0 {
		cancel()
		return reject(wasihttp.RequestBodySize)
	}
	if req.body != nil {
		upload := wasihttp.NewUpload(req.body.reader, request.Trailer)
		if req.body.trailers != nil {
			if err := upload.SetTrailers(req.body.trailers); err != nil {
				cancel()
				return reject(wasihttp.ConfigurationError)
			}
		}
		req.body.upload = upload
		request.Body = upload
	} else {
		request.ContentLength = 0
	}
	future := &httpResult[*httpIncoming]{done: make(chan struct{}), cancel: cancel}
	handle, err := h.pending.AddOwned(future)
	if err != nil {
		cancel()
		return reject(wasihttp.InternalError)
	}
	go func() {
		var timers *wasihttp.RequestDeadlines
		if options != nil {
			request, timers = options.Start(request)
		}
		var stop func() bool
		if req.body != nil {
			stop = context.AfterFunc(request.Context(), func() { _ = req.body.reader.Close() })
		}
		resp, err := h.transport.RoundTrip(request)
		err = timers.EndConnect(err)
		if err != nil {
			cancel()
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			future.publish(nil, wasihttp.TransportError(err), true)
			return
		}
		if resp == nil || resp.StatusCode < 100 || resp.StatusCode > 999 {
			cancel()
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			future.publish(nil, wasihttp.ProtocolError, true)
			return
		}
		if resp.Body == nil {
			resp.Body = http.NoBody
		}
		resp.Body = timers.Body(resp.Body)
		var once sync.Once
		closeBody := func() error {
			once.Do(func() {
				if stop != nil {
					stop()
				}
				cancel()
				_ = resp.Body.Close()
			})
			return nil
		}
		value := &httpIncoming{response: resp, close: closeBody, trailer: func() http.Header { return resp.Trailer }, body: &asyncInput{r: httpBodyReader{resp.Body}}}
		if !future.publish(value, 0, false) {
			_ = closeBody()
		}
	}()
	return wasihttp.OK(handle), nil
}

func (h *httpHost) incomingOptions() []component.Option {
	t := h.t
	resp, respRef := t.Own(httpResponseTag), t.Borrow(httpResponseTag)
	futureRef := t.Borrow(httpResponseFutureTag)
	body, bodyRef := t.Own(httpIncomingBodyTag), t.Borrow(httpIncomingBodyTag)
	trailer, trailerRef := t.Own(httpTrailersFutureTag), t.Borrow(httpTrailersFutureTag)
	fields := t.Own(httpFieldsTag)
	pollable := t.Own(pollableResource)
	result := func(ok component.TypeRef) component.TypeRef { return t.Result(ok, component.TypeRef{}) }
	futureValue := func(ok component.TypeRef) component.TypeRef { return t.Option(result(t.Result(ok, h.code))) }

	options := h.pending.Options(httpTypes, "future-incoming-response")
	options = append(options, h.responses.Options(httpTypes, "incoming-response")...)
	options = append(options, h.incoming.Options(httpTypes, "incoming-body")...)
	options = append(options, h.trailers.Options(httpTypes, "future-trailers")...)
	return append(options,
		h.bind("[method]future-incoming-response.subscribe", []component.TypeRef{futureRef}, pollable,
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				return h.subscribe(h.pending.Get(args[0]).pollable())
			}),
		h.bind("[method]future-incoming-response.get", []component.TypeRef{futureRef}, futureValue(resp),
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				msg, code, ready, failed, taken := h.pending.Get(args[0]).get()
				if !ready {
					return []component.Value{nil}, nil
				}
				if taken {
					return []component.Value{component.ResultValue{IsErr: true}}, nil
				}
				if failed {
					return wasihttp.OK(wasihttp.Failure(code)[0]), nil
				}
				handle, err := h.responses.AddOwned(msg)
				if err != nil {
					_ = msg.close()
					return wasihttp.OK(wasihttp.Failure(wasihttp.InternalError)[0]), nil
				}
				return wasihttp.OK(wasihttp.OK(handle)[0]), nil
			}),
		h.bind("[method]incoming-response.status", []component.TypeRef{respRef}, component.Prim("u16"),
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				return []component.Value{uint32(h.responses.Get(args[0]).response.StatusCode)}, nil
			}),
		h.bind("[method]incoming-response.headers", []component.TypeRef{respRef}, fields,
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				return h.fields.Add(wasihttp.FromHTTP(h.responses.Get(args[0]).response.Header))
			}),
		h.bind("[method]incoming-response.consume", []component.TypeRef{respRef}, result(body),
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				msg := h.responses.Get(args[0])
				if msg.opened {
					return []component.Value{component.ResultValue{IsErr: true}}, nil
				}
				// Keep metadata on the response handle after transferring the body.
				ownedBody := *msg
				handle, err := h.incoming.AddOwned(&ownedBody)
				if err != nil {
					return []component.Value{component.ResultValue{IsErr: true}}, nil
				}
				msg.opened = true
				msg.close = func() error { return nil }
				ownedBody.opened = false
				return wasihttp.OK(handle), nil
			}),
		h.bind("[method]incoming-body.stream", []component.TypeRef{bodyRef}, result(t.Own(inputStreamResource)),
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				msg := h.incoming.Get(args[0])
				if msg.opened {
					return []component.Value{component.ResultValue{IsErr: true}}, nil
				}
				handle, err := h.fs.addOwnedStream(inputStreamResource, &fileStream{read: true, input: msg.body, onDrop: func() { msg.streamOpen = false }})
				if err != nil {
					return []component.Value{component.ResultValue{IsErr: true}}, nil
				}
				msg.opened, msg.streamOpen = true, true
				return wasihttp.OK(handle), nil
			}),
		h.bind("[static]incoming-body.finish", []component.TypeRef{body}, trailer, h.finishIncoming),
		h.bind("[method]future-trailers.subscribe", []component.TypeRef{trailerRef}, pollable,
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				return h.subscribe(h.trailers.Get(args[0]).pollable())
			}),
		h.bind("[method]future-trailers.get", []component.TypeRef{trailerRef}, futureValue(t.Option(fields)),
			func(_ context.Context, args []component.Value) ([]component.Value, error) {
				fields, code, ready, failed, taken := h.trailers.Get(args[0]).get()
				if !ready {
					return []component.Value{nil}, nil
				}
				if taken {
					return []component.Value{component.ResultValue{IsErr: true}}, nil
				}
				if failed {
					return wasihttp.OK(wasihttp.Failure(code)[0]), nil
				}
				var handle component.Value
				if fields != nil {
					owned, err := h.fields.AddOwned(fields)
					if err != nil {
						return wasihttp.OK(wasihttp.Failure(wasihttp.InternalError)[0]), nil
					}
					handle = owned
				}
				return wasihttp.OK(wasihttp.OK(handle)[0]), nil
			}),
	)
}

func (h *httpHost) finishIncoming(ctx context.Context, args []component.Value) ([]component.Value, error) {
	msg := h.incoming.Take(args[0].(uint32))
	if msg.streamOpen {
		_ = msg.close()
		return nil, errors.New("wasi http: incoming body still has a live input stream")
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	future := &httpResult[*wasihttp.Fields]{
		done: make(chan struct{}), cancel: func() {
			cancel()
			_ = msg.close()
		},
	}
	values, err := h.trailers.Add(future)
	if err != nil {
		future.cancel()
		return nil, err
	}
	go func() {
		defer future.cancel()
		var scratch [32 << 10]byte
		for {
			_, err := msg.body.TryRead(scratch[:])
			switch {
			case errors.Is(err, io.EOF):
				var fields *wasihttp.Fields
				if trailer := msg.trailer(); len(trailer) != 0 {
					fields = wasihttp.FromHTTP(trailer)
				}
				future.publish(fields, 0, false)
				return
			case errors.Is(err, ErrWouldBlock):
				err = msg.body.WaitReadable(ctx)
			}
			if err != nil {
				future.publish(nil, wasihttp.ResponseReadError(err), true)
				return
			}
		}
	}()
	return values, nil
}
