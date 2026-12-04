//go:build tinygo && !darwin && !linux && !windows

package socketnet

import "errors"

func interfaceIndex(string) (uint32, error) {
	return 0, errors.New("socket interface lookup is unavailable on this platform")
}
