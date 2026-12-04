//go:build tinygo

package wasiip

import "errors"

type nameResolutionError struct {
	name    string
	failure Failure
}

func (e *nameResolutionError) Error() string {
	return "lookup " + e.name + ": name resolution failed"
}

func NewNameResolutionError(name string, failure Failure) error {
	return &nameResolutionError{name: name, failure: failure}
}

func DNSStatus(err error) (Failure, bool) {
	var dns *nameResolutionError
	if errors.As(err, &dns) && dns != nil {
		return dns.failure, false
	}
	return PermanentFailure, false
}
