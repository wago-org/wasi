package socketnet

import (
	"errors"
	"strconv"
	"strings"
)

var errInvalidIPv6Zone = errors.New("IPv6 zone contains a NUL byte")

// IPv6ScopeID resolves a numeric zone or a local interface name to the scope
// identifier used in socket addresses.
func IPv6ScopeID(zone string) (uint32, error) {
	if zone == "" {
		return 0, nil
	}
	if index, err := strconv.ParseUint(zone, 10, 32); err == nil {
		return uint32(index), nil
	}
	// Native interface lookups can truncate a name at an embedded NUL.
	if strings.IndexByte(zone, 0) >= 0 {
		return 0, errInvalidIPv6Zone
	}
	return interfaceIndex(zone)
}
