//go:build linux || darwin

package core

import "os"

func statOpenFile(file *os.File) (os.FileInfo, error) {
	return file.Stat()
}

func openPathTimesAt(d *fdEntry, name string) (*os.File, uint64) {
	return openMetadataAt(d, name, true)
}
