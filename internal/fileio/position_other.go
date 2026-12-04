//go:build !windows

package fileio

import "os"

// Position needs no lock where positioned I/O leaves the file cursor intact.
type Position struct{}

func (*Position) ReadAt(file *os.File, buffer []byte, offset int64) (int, error) {
	return ReadAt(file, buffer, offset)
}

func (*Position) WriteAt(file *os.File, buffer []byte, offset int64) (int, error) {
	return WriteAt(file, buffer, offset)
}
