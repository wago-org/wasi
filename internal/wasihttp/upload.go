package wasihttp

import (
	"errors"
	"io"
	"net/http"
	"sync"

	"golang.org/x/net/http/httpguts"
)

// Upload publishes outgoing trailers from the body-reader goroutine, after
// the transport has read the request's header and declared trailer names.
type Upload struct {
	io.ReadCloser
	declared http.Header
	mu       sync.Mutex
	trailers http.Header
}

func NewUpload(body io.ReadCloser, declared http.Header) *Upload {
	return &Upload{ReadCloser: body, declared: declared}
}

func (u *Upload) SetTrailers(fields *Fields) error {
	trailers := fields.HTTP()
	for name := range trailers {
		if _, ok := u.declared[name]; !ok || !httpguts.ValidTrailerHeader(name) {
			return errors.New("wasi http: undeclared or invalid trailer field")
		}
	}
	u.mu.Lock()
	u.trailers = trailers
	u.mu.Unlock()
	return nil
}

func (u *Upload) Read(p []byte) (int, error) {
	n, err := u.ReadCloser.Read(p)
	if errors.Is(err, io.EOF) {
		u.mu.Lock()
		for name, values := range u.trailers {
			u.declared[name] = values
		}
		u.trailers = nil
		u.mu.Unlock()
	}
	return n, err
}
