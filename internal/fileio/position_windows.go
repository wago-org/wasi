package fileio

import (
	"os"
	"sync"
)

// Position serializes positioned I/O on handles sharing a file cursor.
// A descriptor and the streams made by duplicating it share a Position.
type Position struct{ mu sync.Mutex }

func (p *Position) ReadAt(file *os.File, buffer []byte, offset int64) (int, error) {
	if p != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
	}
	return ReadAt(file, buffer, offset)
}

func (p *Position) WriteAt(file *os.File, buffer []byte, offset int64) (int, error) {
	if p != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
	}
	return WriteAt(file, buffer, offset)
}
