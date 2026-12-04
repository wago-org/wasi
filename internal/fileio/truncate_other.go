//go:build !darwin && !linux && !windows

package fileio

import "os"

func Truncate(file *os.File, size int64) error { return file.Truncate(size) }
