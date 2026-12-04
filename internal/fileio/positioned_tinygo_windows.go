//go:build tinygo

package fileio

import (
	"io"
	"os"
)

func ReadAt(file *os.File, buffer []byte, offset int64) (int, error) {
	n, err := positionedIO(file, buffer, offset, func(buffer []byte) (int, error) {
		n, err := io.ReadFull(file, buffer)
		if err == io.ErrUnexpectedEOF {
			err = io.EOF
		}
		return n, err
	})
	return n, err
}

func WriteAt(file *os.File, buffer []byte, offset int64) (int, error) {
	n, err := positionedIO(file, buffer, offset, file.Write)
	if err == nil && n < len(buffer) {
		err = io.ErrShortWrite
	}
	return n, err
}

// TinyGo's Windows os.File has no positioned methods. A synchronous Windows
// file handle has one position, including across duplicates, so callers must
// serialize operations on the file object while this temporarily moves it.
func positionedIO(file *os.File, buffer []byte, offset int64, operation func([]byte) (int, error)) (int, error) {
	if len(buffer) == 0 {
		return 0, nil
	}
	saved, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return 0, err
	}
	n, operationErr := operation(buffer)
	_, restoreErr := file.Seek(saved, io.SeekStart)
	if operationErr != nil {
		return n, operationErr
	}
	return n, restoreErr
}
