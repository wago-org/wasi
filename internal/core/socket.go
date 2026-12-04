package core

import (
	"encoding/binary"
	"fmt"
	"io"

	wago "github.com/wago-org/wago"
)

// socketDescriptor owns socket handles that an os.File cannot close.
type socketDescriptor interface {
	io.Closer
	poll(typ byte) Pollable
}

const (
	socketNonblock = 4
	socketPeek     = 1
	socketWaitAll  = 2
	socketTrunc    = 1
	socketRights   = rightFDRead | rightFDWrite | rightFDStatSetFlags | rightFDFilestatGet | rightPollFDReadWrite | rightSockShutdown
)

func openSocketEntry(open SocketOpener) (*fdEntry, error) {
	if open == nil {
		return nil, fmt.Errorf("nil socket opener")
	}
	file, err := open()
	if err != nil {
		if file != nil {
			_ = file.Close()
		}
		return nil, err
	}
	if file == nil {
		return nil, fmt.Errorf("socket opener returned no file")
	}
	entry, err := makeSocketEntry(file)
	if err != nil {
		_ = file.Close()
	}
	return entry, err
}

func takeSocketHandle(open SocketHandleOpener) (uintptr, error) {
	if open == nil {
		return 0, fmt.Errorf("nil socket handle opener")
	}
	return open()
}

func (e *Plugin) socketEntry(fd uint32, right uint64) (*fdEntry, uint64) {
	entry, code := e.entry(fd)
	if code == wasiOK {
		if entry.socketType == 0 {
			return nil, wasiENotsock
		}
		code = require(entry, right)
	}
	return entry, code
}

func (e *Plugin) sockAccept(m wago.HostModule, p, r []uint64) {
	listener, code := e.socketEntry(uint32(p[0]), rightSockAccept)
	if code != wasiOK {
		r[0] = code
		return
	}
	if p[1]&^uint64(socketNonblock) != 0 {
		r[0] = wasiEInval
		return
	}
	mem, ptr := m.Memory(), uint32(p[2])
	if !validMemoryRange(mem, ptr, 4) {
		r[0] = wasiEFault
		return
	}
	if uint32(len(e.fs.fds)) >= e.fs.maxFDs {
		r[0] = wasiEMfile
		return
	}
	entry, err := socketAccept(e.fs.pollCtx, listener)
	if err != nil {
		r[0] = socketErrno(err)
		return
	}
	entry.flags = uint16(p[1])
	entry.rights &= listener.inheriting
	fd, code := e.alloc(entry)
	if code != wasiOK {
		_ = entry.closeFile()
	} else {
		putLe32(mem, ptr, fd)
	}
	r[0] = code
}

func (e *Plugin) sockRecv(m wago.HostModule, p, r []uint64) {
	entry, code := e.socketEntry(uint32(p[0]), rightFDRead)
	recvFlags := p[3]
	if code != wasiOK {
		r[0] = code
		return
	}
	if recvFlags&^uint64(socketPeek|socketWaitAll) != 0 {
		r[0] = wasiEInval
		return
	}
	mem := m.Memory()
	bufs, code := e.iovecs(mem, uint32(p[1]), uint32(p[2]))
	sizePtr, flagsPtr := uint32(p[4]), uint32(p[5])
	if code != wasiOK {
		r[0] = code
		return
	}
	if !validMemoryRange(mem, sizePtr, 4) || !validMemoryRange(mem, flagsPtr, 2) {
		r[0] = wasiEFault
		return
	}
	n, flags, err := socketRecv(e.fs.pollCtx, entry, bufs, uint16(recvFlags))
	r[0] = socketIOCount(mem, sizePtr, n, err)
	if r[0] == wasiOK {
		binary.LittleEndian.PutUint16(mem[flagsPtr:], flags)
	}
}

func (e *Plugin) sockSend(m wago.HostModule, p, r []uint64) {
	entry, code := e.socketEntry(uint32(p[0]), rightFDWrite)
	if code != wasiOK {
		r[0] = code
		return
	}
	if p[3] != 0 {
		r[0] = wasiEInval
		return
	}
	mem, ptr := m.Memory(), uint32(p[4])
	bufs, code := e.iovecs(mem, uint32(p[1]), uint32(p[2]))
	if code != wasiOK {
		r[0] = code
		return
	}
	if !validMemoryRange(mem, ptr, 4) {
		r[0] = wasiEFault
		return
	}
	n, err := socketSend(e.fs.pollCtx, entry, bufs)
	r[0] = socketIOCount(mem, ptr, n, err)
}

func (e *Plugin) sockShutdown(_ wago.HostModule, p, r []uint64) {
	entry, code := e.socketEntry(uint32(p[0]), rightSockShutdown)
	if code == wasiOK {
		if p[1] == 0 || p[1] > 3 {
			code = wasiEInval
		} else {
			code = socketErrno(socketShutdown(entry, uint16(p[1])))
		}
	}
	r[0] = code
}

func socketIOCount(mem []byte, ptr uint32, n int, err error) uint64 {
	if err != nil && n <= 0 {
		return socketErrno(err)
	}
	if n < 0 {
		return wasiEIo
	}
	putLe32(mem, ptr, uint32(n))
	return wasiOK
}
