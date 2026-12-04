//go:build tinygo

package wasihttp

func transportTLSError(error) uint32 { return ProtocolError }
