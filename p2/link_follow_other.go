//go:build !darwin && !linux && !windows

package p2

import "os"

func linkUnderFollow(*os.File, string, *os.File, string) error {
	return hostFS.ENOTSUP
}
