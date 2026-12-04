//go:build darwin && tinygo

package p2

import "syscall"

func createTestFIFO(path string, mode uint32) error { return syscall.Mkfifo(path, mode) }
