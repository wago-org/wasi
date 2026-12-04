package socketnet

import "sync"

type DatagramBuffer [64 << 10]byte

var datagramBuffers = sync.Pool{New: func() any { return new(DatagramBuffer) }}

func TakeDatagramBuffer() *DatagramBuffer { return datagramBuffers.Get().(*DatagramBuffer) }
func PutDatagramBuffer(buffer *DatagramBuffer) {
	datagramBuffers.Put(buffer)
}
