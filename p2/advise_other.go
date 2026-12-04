//go:build !linux

package p2

import "os"

// Advice is optional for hosts without POSIX file-access hints.
func adviseFile(*os.File, int64, int64, uint32) error { return nil }
