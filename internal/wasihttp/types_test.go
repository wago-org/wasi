package wasihttp

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestValidPathAndQuery(t *testing.T) {
	for _, value := range []string{"", "/", "/a/b/c", "/a/../../bar", "/?foo", "?foo", "//hi", "*"} {
		if !ValidPathAndQuery(value) {
			t.Errorf("ValidPathAndQuery(%q) = false, want true", value)
		}
	}
	for _, value := range []string{"a/b/c", "../..", "http://example.com", "/fragment#here", "/space here"} {
		if ValidPathAndQuery(value) {
			t.Errorf("ValidPathAndQuery(%q) = true, want false", value)
		}
	}
}

func TestAsteriskRequestTarget(t *testing.T) {
	for _, build := range []func(context.Context, string, string, string, string, *Fields) (*http.Request, error){
		NewRequest, NewForwardedRequest,
	} {
		ctx := context.Background()
		req, err := build(ctx, http.MethodOptions, "https", "example.invalid", "*", FromHTTP(nil))
		if err != nil {
			t.Fatal(err)
		}
		req.Body, req.ContentLength = http.NoBody, 0
		var wire bytes.Buffer
		if err := req.Write(&wire); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(wire.String(), "OPTIONS * HTTP/1.1\r\nHost: example.invalid\r\n") {
			t.Fatalf("request = %q", wire.String())
		}
		if _, err := build(ctx, http.MethodGet, "https", "example.invalid", "*", FromHTTP(nil)); err == nil {
			t.Fatal("GET accepted an asterisk target")
		}
	}
}
