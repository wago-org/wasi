//go:build !tinygo

package wasiip

import (
	"errors"
	"net"
)

func NewNameResolutionError(name string, failure Failure) error {
	return &net.DNSError{Err: "name resolution failed", Name: name,
		IsNotFound: failure == Unresolvable, IsTemporary: failure == TemporaryFailure}
}

func DNSStatus(err error) (Failure, bool) {
	var dns *net.DNSError
	if !errors.As(err, &dns) || dns == nil {
		return PermanentFailure, false
	}
	if dns.IsNotFound {
		return Unresolvable, dns.IsTimeout
	}
	if dns.IsTemporary || dns.IsTimeout {
		return TemporaryFailure, dns.IsTimeout
	}
	return PermanentFailure, false
}
