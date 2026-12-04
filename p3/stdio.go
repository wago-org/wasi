package p3

import (
	"context"
	"errors"
	"io"
	"syscall"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/commandconfig"
	"github.com/wago-org/wasi/internal/streamio"
	"github.com/wago-org/wasi/p2"
)

func stdioOptions(cfg Config) []component.Option {
	t := component.NewTypeTable()
	u8 := component.Prim("u8")
	errorCode := t.Enum("io", "illegal-byte-sequence", "pipe")
	status := t.Result(component.TypeRef{}, errorCode)
	statusFuture := t.Future(status)
	bytesStream := t.Stream(u8)
	stdinFunc := t.Func(nil, t.Tuple(bytesStream, statusFuture))
	outputFunc := t.Func([]component.TypeRef{bytesStream}, statusFuture)
	resolve := t.Resolver()
	newStatus := func(call component.HostCall) (*component.FutureWriter, component.Value, error) {
		if !call.CanPost() {
			return nil, nil, errors.New("wasi p3: stdio requires an asynchronous export invoked with Instance.Invoke or Instance.CallAsync")
		}
		return call.Instance.NewFutureWithResolver(resolve(*status.TypeIndex), resolve)
	}

	input := cfg.compatInput
	if input == nil {
		input = p2.NewInputStream(cfg.Stdin)
	}
	read := func(call component.HostCall, _ []component.Value) ([]component.Value, error) {
		completion, status, err := newStatus(call)
		if err != nil {
			return nil, err
		}
		writer, stream, err := call.Instance.NewStream(component.PrimitiveDesc{Prim: "u8"})
		if err != nil {
			return nil, err
		}
		streamio.Read(call, writer, streamio.ChunkSize, func(ctx context.Context, buf []byte) (int, error) {
			for {
				n, err := input.TryRead(buf)
				if n != 0 || err != nil && !errors.Is(err, p2.ErrWouldBlock) {
					return n, err
				}
				if err := input.WaitReadable(ctx); err != nil {
					return 0, err
				}
			}
		}, nil, func(err error) { resolveIO(completion, err) })
		return []component.Value{[]component.Value{stream, status}}, nil
	}

	stdout, stderr := commandconfig.OutputPair(cfg.Stdout, cfg.Stderr)
	output := func(writer io.Writer) component.InstanceHostFunc {
		return func(call component.HostCall, args []component.Value) ([]component.Value, error) {
			completion, status, err := newStatus(call)
			if err != nil {
				return nil, err
			}
			wrote := false
			flush := func() error {
				if writer, ok := writer.(interface{ Flush() error }); wrote && ok {
					return writer.Flush()
				}
				return nil
			}
			streamio.Write(call, args[0].(*component.StreamReader), streamio.ChunkSize, func(_ context.Context, data []byte) error {
				wrote = true
				return streamio.WriteAll(writer, data)
			}, flush, func(err error) { resolveIO(completion, err) })
			return []component.Value{status}, nil
		}
	}

	return []component.Option{
		component.WithInstanceImport("wasi:cli/stdin"+version, "read-via-stream", read, stdinFunc, resolve),
		component.WithInstanceImport("wasi:cli/stdout"+version, "write-via-stream", output(stdout), outputFunc, resolve),
		component.WithInstanceImport("wasi:cli/stderr"+version, "write-via-stream", output(stderr), outputFunc, resolve),
	}
}

func resolveIO(future *component.FutureWriter, err error) {
	var result component.ResultValue
	if err != nil {
		result.IsErr = true
		var code uint32
		switch {
		case errors.Is(err, syscall.EILSEQ):
			code = 1
		case errors.Is(err, syscall.EPIPE):
			code = 2
		}
		result.Payload = code
	}
	future.Set(result, func(component.CopyResult) { future.Close() })
}
