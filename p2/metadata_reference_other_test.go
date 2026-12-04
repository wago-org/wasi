//go:build !windows

package p2

import "os"

func referenceMetadata(name string) (os.FileInfo, error) {
	return os.Lstat(name)
}
