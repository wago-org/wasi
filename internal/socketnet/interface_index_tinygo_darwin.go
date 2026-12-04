//go:build tinygo && darwin

package socketnet

import "github.com/wago-org/wasi/internal/tinygodarwin"

func interfaceIndex(name string) (uint32, error) {
	return tinygodarwin.InterfaceIndex(name)
}
