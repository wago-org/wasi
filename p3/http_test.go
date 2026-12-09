package p3_test

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi"
	"github.com/wago-org/wasi/p3"
)

//go:embed testdata/http.wasm
var p3HTTP []byte

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestComponentSendsHTTPRequest(t *testing.T) {
	upload, download := strings.Repeat("ping", 35000), strings.Repeat("pong", 35000)
	for _, test := range []struct {
		name      string
		transport http.RoundTripper
		input     string
		output    string
		want      uint32
	}{
		{"denied", nil, "", "", 15},
		{"response", roundTripFunc(func(req *http.Request) (*http.Response, error) {
			defer req.Body.Close()
			body, err := io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}
			if req.Method != "GET" || req.URL.String() != "https://example.invalid/" || len(body) != 0 {
				return nil, fmt.Errorf("unexpected request %s %v %q", req.Method, req.URL, body)
			}
			return &http.Response{StatusCode: 204, Body: http.NoBody}, nil
		}), "", "", 204},
		{"streamed", roundTripFunc(func(req *http.Request) (*http.Response, error) {
			defer req.Body.Close()
			body, err := io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}
			if string(body) != upload {
				return nil, fmt.Errorf("request received %d bytes, want %d matching bytes", len(body), len(upload))
			}
			return &http.Response{
				StatusCode: 201, Body: io.NopCloser(strings.NewReader(download)),
				Trailer: http.Header{"X-Trace": {"ready"}},
			}, nil
		}), upload, download, 201},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			rt, err := newTestComponentRuntime(t, ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer rt.Close()
			var output bytes.Buffer
			cfg := p3.Config{HTTPTransport: test.transport, Stdin: strings.NewReader(test.input), Stdout: &output}
			err = p3.WithInstance(ctx, rt, p3HTTP, cfg, func(in *component.Instance) error {
				results, err := in.Call(ctx, "exercise", test.input != "")
				if err != nil {
					return err
				}
				if len(results) != 1 || results[0] != test.want {
					t.Errorf("got %v, want [%d]", results, test.want)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if output.String() != test.output {
				t.Errorf("response wrote %d bytes, want %d matching bytes", output.Len(), len(test.output))
			}
		})
	}
}

func TestComponentForwardsHTTPRequest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	guest, err := wasi.NewComponent(ctx, mustTestComponentRuntime(t, ctx), p3HTTP, wasi.WithHTTPClient(roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("the client transport received a forwarded request")
		return nil, fmt.Errorf("unexpected client request")
	})))
	if err != nil {
		t.Fatal(err)
	}
	defer guest.Close()
	results, err := guest.Call(ctx, "forward", false)
	if err != nil || len(results) != 1 || results[0] != uint32(15) {
		t.Fatalf("forward without upstream returned %v, %v", results, err)
	}

	upload, download := strings.Repeat("ping", 35000), strings.Repeat("pong", 35000)
	var output bytes.Buffer
	err = guest.WithInstance(ctx, func(in *component.Instance) error {
		results, err = in.Call(ctx, "forward", true)
		return err
	},
		wasi.WithStdin(strings.NewReader(upload)),
		wasi.WithStdout(&output),
		wasi.WithHTTPNext(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			defer req.Body.Close()
			if req.Method != "GET" || req.URL.String() != "/" || req.Host != "" {
				t.Errorf("forwarded target = %s %v, host %q", req.Method, req.URL, req.Host)
			}
			body, err := io.ReadAll(req.Body)
			if err != nil || string(body) != upload {
				return nil, fmt.Errorf("received %d of %d matching request bytes: %v", len(body), len(upload), err)
			}
			return &http.Response{
				StatusCode: 201,
				Body:       io.NopCloser(strings.NewReader(download)),
				Trailer:    http.Header{"X-Trace": {"ready"}},
			}, nil
		})),
	)
	if err != nil || len(results) != 1 || results[0] != uint32(201) || output.String() != download {
		t.Fatalf("forward returned %v, %v and wrote %d of %d matching response bytes", results, err, output.Len(), len(download))
	}
}

//go:embed testdata/http_server.wasm
var p3HTTPServer []byte

func TestComponentServesHTTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	rt, err := newTestComponentRuntime(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	handler, err := p3.NewHTTPHandler(rt, p3HTTPServer, p3.Config{})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "http://example.invalid/", nil).WithContext(ctx)
	handler.ServeHTTP(w, r)
	if w.Code != 200 || w.Body.String() != "hello from Preview 3" {
		t.Fatalf("got %d %q, want 200 with the streamed body", w.Code, w.Body.String())
	}
}

func TestHTTPMiddlewareForwardsInboundRequest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	handler, err := wasi.NewHTTPHandler(ctx, mustTestComponentRuntime(t, ctx), p3HTTPServer, wasi.WithHTTPNext(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		if req.Method != "POST" || req.URL.String() != "http://example.invalid/path?q=1" ||
			req.Host != "example.invalid" || req.Header.Get("X-Client") != "inbound" {
			t.Errorf("unexpected forwarded request: %s %v, host %q, headers %v", req.Method, req.URL, req.Host, req.Header)
		}
		length := int64(7)
		if _, chunked := req.Trailer["X-Upload"]; chunked {
			length = -1
		}
		if req.ContentLength != length {
			t.Errorf("forwarded length = %d, want %d", req.ContentLength, length)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil || string(body) != "payload" {
			return nil, fmt.Errorf("forwarded body = %q, %v", body, err)
		}
		if length < 0 && req.Trailer.Get("X-Upload") != "done" {
			t.Errorf("forwarded request trailers = %v", req.Trailer)
		}
		return &http.Response{
			StatusCode: 201,
			Header:     http.Header{"X-Response": {"upstream"}},
			Body:       io.NopCloser(strings.NewReader("streamed reply")),
			Trailer:    http.Header{"X-Download": {"done"}},
		}, nil
	})))
	if err != nil {
		t.Fatal(err)
	}
	defer handler.Close()
	chunked, err := http.ReadRequest(bufio.NewReader(strings.NewReader(
		"POST /path?q=1 HTTP/1.1\r\nHost: example.invalid\r\nTransfer-Encoding: chunked\r\n" +
			"X-Client: inbound\r\nTrailer: X-Upload\r\n\r\n7\r\npayload\r\n0\r\nX-Upload: done\r\n\r\n",
	)))
	if err != nil {
		t.Fatal(err)
	}
	fixed := httptest.NewRequest("POST", "http://example.invalid/path?q=1", strings.NewReader("payload"))
	fixed.Header.Set("X-Client", "inbound")
	for _, req := range []*http.Request{chunked, fixed} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req.WithContext(ctx))
		response := recorder.Result()
		defer response.Body.Close()
		if response.StatusCode != 201 || recorder.Body.String() != "streamed reply" ||
			response.Header.Get("X-Response") != "upstream" || response.Trailer.Get("X-Download") != "done" {
			t.Errorf("forwarded response = %d %q, headers %v, trailers %v",
				response.StatusCode, recorder.Body, response.Header, response.Trailer)
		}
	}
}

func TestHTTPMiddlewareForwardsAsteriskTarget(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	handler, err := wasi.NewHTTPHandler(ctx, mustTestComponentRuntime(t, ctx), p3HTTPServer, wasi.WithHTTPNext(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		var wire bytes.Buffer
		if err := req.Write(&wire); err != nil {
			return nil, err
		}
		if !strings.HasPrefix(wire.String(), "OPTIONS * HTTP/1.1\r\nHost: example.invalid\r\n") {
			return nil, fmt.Errorf("forwarded request = %q", wire.String())
		}
		return &http.Response{StatusCode: 204, Body: http.NoBody}, nil
	})))
	if err != nil {
		t.Fatal(err)
	}
	defer handler.Close()
	req, err := http.ReadRequest(bufio.NewReader(strings.NewReader("OPTIONS * HTTP/1.1\r\nHost: example.invalid\r\n\r\n")))
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req.WithContext(ctx))
	if recorder.Code != 204 {
		t.Fatalf("response = %d %q, want 204", recorder.Code, recorder.Body.String())
	}
}
