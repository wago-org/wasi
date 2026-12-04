//go:build !windows || !tinygo

package fileio

import "os"

func ReadAt(file *os.File, buffer []byte, offset int64) (int, error) {
	return file.ReadAt(buffer, offset)
}

func WriteAt(file *os.File, buffer []byte, offset int64) (int, error) {
	return file.WriteAt(buffer, offset)
}
