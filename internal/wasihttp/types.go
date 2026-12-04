package wasihttp

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/wasiip"
	"golang.org/x/net/http/httpguts"
)

const (
	DNSTimeout            = 0
	DestinationNotFound   = 2
	ConnectionRefused     = 6
	ConnectionTerminated  = 7
	ConnectionTimeout     = 8
	ConnectionReadTimeout = 9
	TLSProtocolError      = 12
	TLSCertificateError   = 13
	RequestDenied         = 15
	RequestBodySize       = 17
	RequestURIInvalid     = 19
	ResponseIncomplete    = 25
	ProtocolError         = 35
	ConfigurationError    = 37
	InternalError         = 38
)

var (
	ErrTLSProtocol    = errors.New("wasi HTTPS: TLS protocol error")
	ErrTLSCertificate = errors.New("wasi HTTPS: TLS certificate verification failed")
)

var methods = [...]string{"GET", "HEAD", "POST", "PUT", "DELETE", "CONNECT", "OPTIONS", "TRACE", "PATCH"}

func Method(v component.VariantValue) (string, bool) {
	if v.Disc < uint32(len(methods)) {
		return methods[v.Disc], true
	}
	method := v.Payload.(string)
	return method, httpguts.ValidHeaderFieldName(method)
}

func MethodValue(method string) component.VariantValue {
	for i, known := range methods {
		if method == known {
			return component.VariantValue{Disc: uint32(i)}
		}
	}
	return component.VariantValue{Disc: uint32(len(methods)), Payload: method}
}

func SchemeValue(scheme string) component.VariantValue {
	switch scheme {
	case "http":
		return component.VariantValue{}
	case "https":
		return component.VariantValue{Disc: 1}
	default:
		return component.VariantValue{Disc: 2, Payload: scheme}
	}
}

func Scheme(v component.VariantValue) (string, bool) {
	switch v.Disc {
	case 0:
		return "http", true
	case 1:
		return "https", true
	default:
		scheme := v.Payload.(string)
		return strings.ToLower(scheme), schemePattern.MatchString(scheme)
	}
}

var schemePattern = regexp.MustCompile("^[a-zA-Z][a-zA-Z0-9+.-]*$")

func ParseTarget(scheme, authority, path string) (*url.URL, error) {
	if scheme == "" {
		scheme = "https"
	}
	if path == "" {
		path = "/"
	}
	if !ValidAuthority(authority) || !ValidPath(path) {
		return nil, errors.New("invalid HTTP target")
	}
	return url.Parse(scheme + "://" + authority + path)
}

// NewRequest constructs an outbound HTTP request, preserving unknown-length
// body streams and predeclaring any trailer names for the transport.
func NewRequest(ctx context.Context, method, scheme, authority, path string, fields *Fields) (*http.Request, error) {
	asterisk := method == http.MethodOptions && path == "*"
	if asterisk {
		path = ""
	}
	target, err := ParseTarget(scheme, authority, path)
	if err != nil {
		return nil, err
	}
	request, err := newRequest(ctx, method, target.String(), fields)
	if err == nil && asterisk {
		request.URL.Path = "*"
	}
	return request, err
}

// NewForwardedRequest preserves absent URI parts on a request forwarded to a
// middleware handler. The handler can accept a relative request target.
func NewForwardedRequest(ctx context.Context, method, scheme, authority, path string, fields *Fields) (*http.Request, error) {
	asterisk := method == http.MethodOptions && path == "*"
	if (!asterisk && !ValidPath(path)) || authority != "" && !ValidAuthority(authority) {
		return nil, errors.New("invalid HTTP target")
	}
	target, err := url.ParseRequestURI(path)
	if err != nil {
		return nil, err
	}
	request, err := newRequest(ctx, method, "", fields)
	if err != nil {
		return nil, err
	}
	target.Scheme = scheme
	target.Host = authority
	request.URL = target
	request.Host = authority
	return request, nil
}

func newRequest(ctx context.Context, method, target string, fields *Fields) (*http.Request, error) {
	request, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, err
	}
	request.Header = fields.HTTP()
	request.ContentLength = -1
	if length := request.Header.Values("Content-Length"); len(length) != 0 {
		if len(length) != 1 {
			return nil, errors.New("invalid Content-Length")
		}
		n, err := strconv.ParseInt(length[0], 10, 64)
		if err != nil || n < 0 {
			return nil, errors.New("invalid Content-Length")
		}
		request.ContentLength = n
		request.Header.Del("Content-Length")
	}
	for _, value := range request.Header.Values("Trailer") {
		for _, name := range strings.Split(value, ",") {
			name = http.CanonicalHeaderKey(strings.TrimSpace(name))
			if !httpguts.ValidTrailerHeader(name) || !httpguts.ValidHeaderFieldName(name) {
				return nil, errors.New("invalid Trailer header")
			}
			if request.Trailer == nil {
				request.Trailer = make(http.Header)
			}
			request.Trailer[name] = nil
		}
	}
	request.Header.Del("Trailer")
	if len(request.Trailer) != 0 && request.ContentLength >= 0 {
		return nil, errors.New("trailers require an unknown Content-Length")
	}
	return request, nil
}

func ValidAuthority(value string) bool {
	return !strings.Contains(value, "@") && ValidURIAuthority(value)
}

func ValidURIAuthority(value string) bool {
	if value == "" || strings.ContainsAny(value, "/?#") || strings.Count(value, "@") > 1 {
		return false
	}
	u, err := url.Parse("http://" + value)
	return err == nil && u.Hostname() != "" && u.Path == "" &&
		(strings.HasPrefix(u.Host, "[") || strings.Count(u.Host, ":") <= 1)
}

func ValidPath(value string) bool {
	if !strings.HasPrefix(value, "/") || strings.Contains(value, "#") {
		return false
	}
	_, err := url.ParseRequestURI(value)
	return err == nil
}

// ValidPathAndQuery accepts an absolute path, an omitted path with a query,
// the empty value, or the asterisk used by OPTIONS.
func ValidPathAndQuery(value string) bool {
	if value == "*" {
		return true
	}
	if value != "" && value[0] != '/' && value[0] != '?' {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c >= 0x80 || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			continue
		}
		if !strings.ContainsRune("-._~%!$&'()*+,;=:@/?", rune(c)) {
			return false
		}
	}
	return true
}

func ErrorType(t *component.TypeTable) component.TypeRef {
	str, u8, u16, u32, u64 := component.Prim("string"), component.Prim("u8"), component.Prim("u16"), component.Prim("u32"), component.Prim("u64")
	optStr, optU32, optU64 := t.Option(str), t.Option(u32), t.Option(u64)
	field := t.Record("field-name", optStr, "field-size", optU32)
	return t.Variant(
		component.VariantCaseSpec{Name: "DNS-timeout"},
		component.VariantCaseSpec{Name: "DNS-error", Type: t.Record("rcode", optStr, "info-code", t.Option(u16))},
		component.VariantCaseSpec{Name: "destination-not-found"},
		component.VariantCaseSpec{Name: "destination-unavailable"},
		component.VariantCaseSpec{Name: "destination-IP-prohibited"},
		component.VariantCaseSpec{Name: "destination-IP-unroutable"},
		component.VariantCaseSpec{Name: "connection-refused"},
		component.VariantCaseSpec{Name: "connection-terminated"},
		component.VariantCaseSpec{Name: "connection-timeout"},
		component.VariantCaseSpec{Name: "connection-read-timeout"},
		component.VariantCaseSpec{Name: "connection-write-timeout"},
		component.VariantCaseSpec{Name: "connection-limit-reached"},
		component.VariantCaseSpec{Name: "TLS-protocol-error"},
		component.VariantCaseSpec{Name: "TLS-certificate-error"},
		component.VariantCaseSpec{Name: "TLS-alert-received", Type: t.Record("alert-id", t.Option(u8), "alert-message", optStr)},
		component.VariantCaseSpec{Name: "HTTP-request-denied"},
		component.VariantCaseSpec{Name: "HTTP-request-length-required"},
		component.VariantCaseSpec{Name: "HTTP-request-body-size", Type: optU64},
		component.VariantCaseSpec{Name: "HTTP-request-method-invalid"},
		component.VariantCaseSpec{Name: "HTTP-request-URI-invalid"},
		component.VariantCaseSpec{Name: "HTTP-request-URI-too-long"},
		component.VariantCaseSpec{Name: "HTTP-request-header-section-size", Type: optU32},
		component.VariantCaseSpec{Name: "HTTP-request-header-size", Type: t.Option(field)},
		component.VariantCaseSpec{Name: "HTTP-request-trailer-section-size", Type: optU32},
		component.VariantCaseSpec{Name: "HTTP-request-trailer-size", Type: field},
		component.VariantCaseSpec{Name: "HTTP-response-incomplete"},
		component.VariantCaseSpec{Name: "HTTP-response-header-section-size", Type: optU32},
		component.VariantCaseSpec{Name: "HTTP-response-header-size", Type: field},
		component.VariantCaseSpec{Name: "HTTP-response-body-size", Type: optU64},
		component.VariantCaseSpec{Name: "HTTP-response-trailer-section-size", Type: optU32},
		component.VariantCaseSpec{Name: "HTTP-response-trailer-size", Type: field},
		component.VariantCaseSpec{Name: "HTTP-response-transfer-coding", Type: optStr},
		component.VariantCaseSpec{Name: "HTTP-response-content-coding", Type: optStr},
		component.VariantCaseSpec{Name: "HTTP-response-timeout"},
		component.VariantCaseSpec{Name: "HTTP-upgrade-failed"},
		component.VariantCaseSpec{Name: "HTTP-protocol-error"},
		component.VariantCaseSpec{Name: "loop-detected"},
		component.VariantCaseSpec{Name: "configuration-error"},
		component.VariantCaseSpec{Name: "internal-error", Type: optStr},
	)
}

func MethodType(t *component.TypeTable) component.TypeRef {
	cases := make([]component.VariantCaseSpec, 0, len(methods)+1)
	for _, method := range methods {
		cases = append(cases, component.VariantCaseSpec{Name: strings.ToLower(method)})
	}
	return t.Variant(append(cases, component.VariantCaseSpec{Name: "other", Type: component.Prim("string")})...)
}

func SchemeType(t *component.TypeTable) component.TypeRef {
	return t.Variant(component.VariantCaseSpec{Name: "HTTP"}, component.VariantCaseSpec{Name: "HTTPS"}, component.VariantCaseSpec{Name: "other", Type: component.Prim("string")})
}

func TransportError(err error) uint32 {
	var timeout net.Error
	dns, dnsTimeout := wasiip.DNSStatus(err)
	switch {
	case errors.Is(err, errConnectTimeout):
		return ConnectionTimeout
	case errors.Is(err, errReadTimeout):
		return ConnectionReadTimeout
	case errors.Is(err, os.ErrPermission):
		return RequestDenied
	case dnsTimeout:
		return DNSTimeout
	case dns == wasiip.Unresolvable:
		return DestinationNotFound
	case errors.Is(err, syscall.ECONNREFUSED):
		return ConnectionRefused
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		return ConnectionTerminated
	case errors.Is(err, ErrTLSProtocol):
		return TLSProtocolError
	case errors.Is(err, ErrTLSCertificate):
		return TLSCertificateError
	case errors.As(err, &timeout) && timeout.Timeout():
		return ConnectionTimeout
	default:
		return transportTLSError(err)
	}
}

func ResponseReadError(err error) uint32 {
	if errors.Is(err, errReadTimeout) {
		return ConnectionReadTimeout
	}
	return ResponseIncomplete
}
