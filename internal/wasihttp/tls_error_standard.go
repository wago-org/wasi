//go:build !tinygo

package wasihttp

import (
	"crypto/tls"
	"errors"
)

func transportTLSError(err error) uint32 {
	var verification *tls.CertificateVerificationError
	if errors.As(err, &verification) {
		return TLSCertificateError
	}
	var record tls.RecordHeaderError
	if errors.As(err, &record) {
		return TLSProtocolError
	}
	return ProtocolError
}
