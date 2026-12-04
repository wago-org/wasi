package wasihttp

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"
)

func TestRequestTimeouts(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://example.test", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("connect", func(t *testing.T) {
		ctx, deadlines := (Timeouts{uint64(0), nil, nil}).Start(request)
		<-ctx.Context().Done()
		if got := TransportError(deadlines.EndConnect(ctx.Context().Err())); got != ConnectionTimeout {
			t.Fatalf("transport error %d, want %d", got, ConnectionTimeout)
		}
	})
	for _, check := range []struct {
		name     string
		options  Timeouts
		readOnce bool
	}{
		{"first-byte", Timeouts{nil, uint64(0), nil}, false},
		{"between-bytes", Timeouts{nil, nil, uint64(0)}, true},
	} {
		t.Run(check.name, func(t *testing.T) {
			_, deadlines := check.options.Start(request)
			reader, writer := io.Pipe()
			defer writer.Close()
			body := deadlines.Body(reader)
			defer body.Close()
			var data [1]byte
			if check.readOnce {
				go func() { _, _ = writer.Write([]byte{'a'}) }()
				if _, err := io.ReadFull(body, data[:]); err != nil || data[0] != 'a' {
					t.Fatalf("first byte = %q, %v", data, err)
				}
			}
			if _, err := body.Read(data[:]); err == nil || ResponseReadError(err) != ConnectionReadTimeout {
				t.Fatalf("body read error %v, want a response timeout", err)
			}
		})
	}
}
