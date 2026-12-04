package wasihttp

import "net/http"

// EnableFullDuplex lets a streaming response write while the guest is still
// reading the request. Middleware can expose the underlying writer via Unwrap.
func EnableFullDuplex(writer http.ResponseWriter) {
	for writer != nil {
		switch current := writer.(type) {
		case interface{ EnableFullDuplex() error }:
			_ = current.EnableFullDuplex()
			return
		case interface{ Unwrap() http.ResponseWriter }:
			writer = current.Unwrap()
		default:
			return
		}
	}
}
