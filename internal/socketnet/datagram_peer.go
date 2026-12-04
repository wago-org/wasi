package socketnet

import (
	"net/netip"
	"runtime"
)

// NeedsLogicalUDPPeer reports whether changing the kernel peer could clear the
// specific interface address selected by bind. Call it with the original bind
// address, since a wildcard socket can acquire a concrete address on connect.
func NeedsLogicalUDPPeer(bind netip.AddrPort) bool {
	return runtime.GOOS == "darwin" && !bind.Addr().IsUnspecified()
}
