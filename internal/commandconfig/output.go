package commandconfig

import (
	"io"
	"sync"
)

type serialOutput struct {
	io.Writer
	mu *sync.Mutex
}

// OutputPair serializes writes from both previews, including when stdout
// and stderr point to the same writer.
func OutputPair(stdout, stderr io.Writer) (io.Writer, io.Writer) {
	var mu *sync.Mutex
	wrap := func(writer io.Writer) io.Writer {
		if writer == nil || writer == io.Discard {
			return io.Discard
		}
		if _, ok := writer.(*serialOutput); ok {
			return writer
		}
		if mu == nil {
			mu = new(sync.Mutex)
		}
		return &serialOutput{Writer: writer, mu: mu}
	}
	return wrap(stdout), wrap(stderr)
}

func (w *serialOutput) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.Writer.Write(data)
}

func (w *serialOutput) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if writer, ok := w.Writer.(interface{ Flush() error }); ok {
		return writer.Flush()
	}
	return nil
}
