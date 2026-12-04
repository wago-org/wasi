//go:build !tinygo && (darwin || linux)

package core

import "os"

func controlHostFD(file *os.File, operation func(uintptr)) error {
	fd, err := file.SyscallConn()
	if err != nil {
		return err
	}
	return fd.Control(operation)
}
