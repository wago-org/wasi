package p3

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"io"
	"sync"

	component "github.com/wago-org/component-model"
)

// A Preview 3 random request may return fewer bytes than the requested maximum.
const randomChunk = 64 << 10

func randomOptions(random io.Reader) []component.Option {
	if random == nil {
		random = rand.Reader
	}
	readBytes := func(_ context.Context, args []component.Value) ([]component.Value, error) {
		length := min(args[0].(uint64), randomChunk)
		buf := make([]byte, int(length))
		if _, err := io.ReadFull(random, buf); err != nil {
			return nil, err
		}
		return []component.Value{buf}, nil
	}
	readUint64 := func(context.Context, []component.Value) ([]component.Value, error) {
		var buf [8]byte
		if _, err := io.ReadFull(random, buf[:]); err != nil {
			return nil, err
		}
		return []component.Value{binary.LittleEndian.Uint64(buf[:])}, nil
	}
	readSeed := sync.OnceValues(func() ([]component.Value, error) {
		var buf [16]byte
		if _, err := io.ReadFull(random, buf[:]); err != nil {
			return nil, err
		}
		return []component.Value{[]component.Value{
			binary.LittleEndian.Uint64(buf[:8]), binary.LittleEndian.Uint64(buf[8:]),
		}}, nil
	})

	t := component.NewTypeTable()
	u64 := component.Prim("u64")
	list := t.List(component.Prim("u8"))
	seed := t.Tuple(u64, u64)
	const secure = "wasi:random/random" + version
	const insecure = "wasi:random/insecure" + version
	return []component.Option{
		importFunc(t, secure, "get-random-bytes", []component.TypeRef{u64}, list, readBytes),
		importFunc(t, secure, "get-random-u64", nil, u64, readUint64),
		importFunc(t, insecure, "get-insecure-random-bytes", []component.TypeRef{u64}, list, readBytes),
		importFunc(t, insecure, "get-insecure-random-u64", nil, u64, readUint64),
		importFunc(t, "wasi:random/insecure-seed"+version, "get-insecure-seed", nil, seed,
			func(context.Context, []component.Value) ([]component.Value, error) { return readSeed() }),
	}
}
