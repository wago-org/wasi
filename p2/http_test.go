package p2_test

import (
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
	"github.com/wago-org/wasi/p2"
)

//go:embed testdata/http.wasm
var p2HTTP []byte

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestComponentSendsHTTPRequest(t *testing.T) {
	for _, test := range []struct {
		name      string
		transport http.RoundTripper
		want      uint32
	}{
		{"denied", nil, 15},
		{"response", roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method != "GET" || req.URL.String() != "https://example.invalid/" || req.Body != nil {
				return nil, fmt.Errorf("unexpected request %s %v", req.Method, req.URL)
			}
			return &http.Response{
				StatusCode: 201, Body: io.NopCloser(strings.NewReader("pong and unread bytes")),
				Trailer: http.Header{"X-Trace": {"ready"}},
			}, nil
		}), 201},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			rt, err := newTestComponentRuntime(t, ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer rt.Close()
			err = p2.WithInstance(ctx, rt, p2HTTP, p2.Config{HTTPTransport: test.transport}, func(in *component.Instance) error {
				results, err := in.Call(ctx, "exercise")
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
		})
	}
}

//go:embed testdata/http_server.wasm
var p2HTTPServer []byte

func TestComponentServesHTTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	rt, err := newTestComponentRuntime(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	handler, err := p2.NewHTTPHandler(rt, p2HTTPServer, p2.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		method string
		status int
	}{{"POST", 204}, {"GET", 502}, {"POST", 204}} {
		r := httptest.NewRequest(test.method, "http://example.invalid/", nil).WithContext(ctx)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != test.status {
			t.Errorf("%s returned status %d, want %d", test.method, w.Code, test.status)
		}
	}
}
