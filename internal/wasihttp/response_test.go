package wasihttp

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

type duplexWriter struct {
	http.ResponseWriter
	enabled bool
}

func (w *duplexWriter) EnableFullDuplex() error {
	w.enabled = true
	return nil
}

type wrappedResponseWriter struct{ http.ResponseWriter }

func (w wrappedResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func TestEnableFullDuplexUnwrapsMiddleware(t *testing.T) {
	writer := &duplexWriter{ResponseWriter: httptest.NewRecorder()}
	EnableFullDuplex(wrappedResponseWriter{wrappedResponseWriter{writer}})
	if !writer.enabled {
		t.Fatal("underlying response writer did not enable full duplex")
	}
}
