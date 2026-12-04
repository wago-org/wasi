//go:build !windows

package fileio

import "os"

func Sync(file *os.File) error { return file.Sync() }
