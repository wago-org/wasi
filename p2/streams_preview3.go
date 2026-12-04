package p2

import (
	"context"
	"fmt"
	"io"
	"math"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/streamio"
)

func preview3FileStreams(state *filesystemState, t *component.TypeTable, borrow, fileType, errorCode component.TypeRef) []component.Option {
	u8 := component.Prim("u8")
	u64 := component.Prim("u64")
	status := t.Result(component.TypeRef{}, errorCode)
	future := t.Future(status)
	stream := t.Stream(u8)
	readSignature := t.Func([]component.TypeRef{borrow, u64}, t.Tuple(stream, future))
	writeSignature := t.Func([]component.TypeRef{borrow, stream, u64}, future)
	appendSignature := t.Func([]component.TypeRef{borrow, stream}, future)
	entry := t.Record("type", fileType, "name", component.Prim("string"))
	directoryStream := t.Stream(entry)
	directorySignature := t.Func([]component.TypeRef{borrow}, t.Tuple(directoryStream, future))
	resolve := t.Resolver()
	size := int(min(streamio.ChunkSize, state.limits.ioLimit()))

	newCompletion := func(call component.HostCall) (*component.FutureWriter, component.Value, error) {
		if !call.CanPost() {
			return nil, nil, fmt.Errorf("wasi p3: filesystem streams require Instance.CallAsync")
		}
		return call.Instance.NewFutureWithResolver(resolve(*status.TypeIndex), resolve)
	}
	read := func(call component.HostCall, args []component.Value) ([]component.Value, error) {
		node, err := state.desc(args[0].(uint32))
		if err != nil {
			return nil, err
		}
		completion, future, err := newCompletion(call)
		if err != nil {
			return nil, err
		}
		writer, stream, err := call.Instance.NewStream(component.PrimitiveDesc{Prim: "u8"})
		if err != nil {
			return nil, err
		}
		results := []component.Value{[]component.Value{stream, future}}
		rep, fd, err := state.openPreview3Stream(node, true, false, args[1].(uint64))
		if err != nil {
			writer.Close()
			resolveFileStream(completion, err)
			return results, nil
		}
		reader := io.NewSectionReader(fd, fd.pos, math.MaxInt64-fd.pos)
		streamio.Read(call, writer, size, func(_ context.Context, buf []byte) (int, error) {
			return reader.Read(buf)
		}, func() error { return state.dropStream(rep) }, func(err error) {
			resolveFileStream(completion, err)
		})
		return results, nil
	}
	write := func(appendMode bool) component.InstanceHostFunc {
		return func(call component.HostCall, args []component.Value) ([]component.Value, error) {
			node, err := state.desc(args[0].(uint32))
			if err != nil {
				return nil, err
			}
			completion, future, err := newCompletion(call)
			if err != nil {
				return nil, err
			}
			reader := args[1].(*component.StreamReader)
			var offset uint64
			if !appendMode {
				offset = args[2].(uint64)
			}
			rep, fd, err := state.openPreview3Stream(node, false, appendMode, offset)
			if err != nil {
				reader.Close()
				resolveFileStream(completion, err)
				return []component.Value{future}, nil
			}
			streamio.Write(call, reader, size, func(_ context.Context, data []byte) error {
				return streamio.WriteAll(fd, data)
			}, func() error { return state.dropStream(rep) }, func(err error) {
				resolveFileStream(completion, err)
			})
			return []component.Value{future}, nil
		}
	}
	readDirectory := func(call component.HostCall, args []component.Value) ([]component.Value, error) {
		node, err := state.desc(args[0].(uint32))
		if err != nil {
			return nil, err
		}
		completion, future, err := newCompletion(call)
		if err != nil {
			return nil, err
		}
		writer, stream, err := call.Instance.NewStreamWithResolver(resolve(*entry.TypeIndex), resolve)
		if err != nil {
			return nil, err
		}
		results := []component.Value{[]component.Value{stream, future}}
		rep, directory, err := state.openDirectoryStream(node)
		if err != nil {
			writer.Close()
			resolveFileStream(completion, err)
			return results, nil
		}
		streamio.ReadValues(call, writer, 1, min(state.limits.MaxDirectoryEntryBytes, 4096), func(_ context.Context, buf []component.Value) (int, error) {
			name, kind, err := directory.nextEntry(state.limits.MaxDirectoryEntryBytes)
			if err != nil {
				return 0, err
			}
			buf[0] = []component.Value{p3DescriptorTypeValue(kind), name}
			return 1, nil
		}, func() error { return state.dropDirectoryStream(rep) }, func(err error) {
			resolveFileStream(completion, err)
		})
		return results, nil
	}

	return []component.Option{
		component.WithInstanceImport(p3Filesystem, "[method]descriptor.read-via-stream", read, readSignature, resolve),
		component.WithInstanceImport(p3Filesystem, "[method]descriptor.write-via-stream", write(false), writeSignature, resolve),
		component.WithInstanceImport(p3Filesystem, "[method]descriptor.append-via-stream", write(true), appendSignature, resolve),
		component.WithInstanceImport(p3Filesystem, "[method]descriptor.read-directory", readDirectory, directorySignature, resolve),
	}
}

func (s *filesystemState) openPreview3Stream(node *descriptorNode, read, appendMode bool, offset uint64) (uint32, *fileStream, error) {
	required := uint32(2)
	if read {
		required = 1
	}
	if node.flags&required == 0 {
		return 0, nil, hostFS.EBADF
	}
	if node.isDir {
		return 0, nil, hostFS.EISDIR
	}
	pos, err := checkedOffset(offset)
	if err != nil {
		return 0, nil, hostFS.EINVAL
	}
	file, err := dupFile(node.file)
	if err != nil {
		return 0, nil, err
	}
	stream := &fileStream{file: file, pos: pos, position: &node.position, read: read}
	if appendMode {
		stream.append = node.append
	}
	rep, err := s.addStream(stream)
	if err != nil {
		_ = file.Close()
		return 0, nil, err
	}
	return rep, stream, nil
}

func resolveFileStream(future *component.FutureWriter, err error) {
	var result component.ResultValue
	if err != nil {
		result = component.ResultValue{IsErr: true, Payload: p3FilesystemError(fsError(err))}
	}
	future.Set(result, func(component.CopyResult) { future.Close() })
}
