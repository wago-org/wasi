package p2

import (
	"context"
	"io/fs"
	"strings"
	"time"

	component "github.com/wago-org/component-model"
	"github.com/wago-org/wasi/internal/wasiiface"
)

const (
	p3Filesystem = "wasi:filesystem/types@0.3.2"
	p3Preopens   = "wasi:filesystem/preopens@0.3.2"
	p3Descriptor = 0x030003
)

// Preview3HostOptions opens one set of preopens for Preview 3 and any
// Preview 2 interfaces imported by a mixed-preview component.
func Preview3HostOptions(compat Config) ([]component.Option, func(), error) {
	if err := validateLimits(compat.Limits); err != nil {
		return nil, nil, err
	}
	if err := validateMounts(compat.Mounts); err != nil {
		return nil, nil, err
	}
	closeMounts := func() {}
	var state *filesystemState
	if len(compat.Mounts) != 0 {
		var err error
		state, err = prepareFilesystem(compat.Mounts, compat.Limits)
		if err != nil {
			return nil, nil, err
		}
		closeMounts = state.closeMounts
	}
	filesystem := func() *filesystemState {
		if state == nil {
			state = newFilesystem(nil, compat.Limits)
		}
		if compat.WallClock != nil {
			state.wall = compat.WallClock
		}
		return state
	}
	options := []component.Option{component.WithMatchingInterfaceOptions(func(name string) bool {
		return strings.HasPrefix(name, "wasi:filesystem/") && wasiiface.InSeries(name, "0.3")
	}, func() []component.Option { return preview3FilesystemOptions(filesystem()) }), component.WithMatchingInterfaceOptions(func(name string) bool {
		return strings.HasPrefix(name, "wasi:") && wasiiface.InSeries(name, "0.2")
	}, func() []component.Option {
		cfg := compat
		cfg.filesystem = filesystem()
		return instanceOptions(cfg, true)
	})}
	return options, closeMounts, nil
}

func preview3FilesystemOptions(state *filesystemState) []component.Option {
	common := commonFilesystemBindings(state, p3Descriptor, filesystemEncoding{
		fileType: p3DescriptorTypeValue,
		preview3: true,
		stat: func(info fs.FileInfo) component.Value {
			nlink, atime, mtime, ctime, _, _ := hostStat(info)
			instant := func(t time.Time) []component.Value { return []component.Value{t.Unix(), uint32(t.Nanosecond())} }
			return []component.Value{
				p3DescriptorTypeValue(descriptorKind(info)), nlink, uint64(info.Size()),
				instant(atime), instant(mtime), instant(ctime),
			}
		},
	})
	ops := commonFilesystemOperations(state, true)
	t := component.NewTypeTable()
	own := t.Own(p3Descriptor)
	borrow := t.Borrow(p3Descriptor)
	str := component.Prim("string")
	u64 := component.Prim("u64")
	pathFlags := t.Flags("symlink-follow")
	openFlags := t.Flags("create", "directory", "exclusive", "truncate")
	descFlags := t.Flags("read", "write", "file-integrity-sync", "data-integrity-sync", "requested-write-sync", "mutate-directory")

	errCode := t.Variant(
		p3Case("access"), p3Case("already"), p3Case("bad-descriptor"),
		p3Case("busy"), p3Case("deadlock"), p3Case("quota"), p3Case("exist"),
		p3Case("file-too-large"), p3Case("illegal-byte-sequence"), p3Case("in-progress"),
		p3Case("interrupted"), p3Case("invalid"), p3Case("io"), p3Case("is-directory"),
		p3Case("loop"), p3Case("too-many-links"), p3Case("message-size"),
		p3Case("name-too-long"), p3Case("no-device"), p3Case("no-entry"),
		p3Case("no-lock"), p3Case("insufficient-memory"), p3Case("insufficient-space"),
		p3Case("not-directory"), p3Case("not-empty"), p3Case("not-recoverable"),
		p3Case("unsupported"), p3Case("no-tty"), p3Case("no-such-device"),
		p3Case("overflow"), p3Case("not-permitted"), p3Case("pipe"), p3Case("read-only"),
		p3Case("invalid-seek"), p3Case("text-file-busy"), p3Case("cross-device"),
		component.VariantCaseSpec{Name: "other", Type: t.Option(str)},
	)
	fileType := t.Variant(
		p3Case("block-device"), p3Case("character-device"), p3Case("directory"),
		p3Case("fifo"), p3Case("symbolic-link"), p3Case("regular-file"), p3Case("socket"),
		component.VariantCaseSpec{Name: "other", Type: t.Option(str)},
	)
	instantType := t.Record("seconds", component.Prim("s64"), "nanoseconds", component.Prim("u32"))
	instant := t.Option(instantType)
	timestamp := t.Variant(p3Case("no-change"), p3Case("now"), component.VariantCaseSpec{Name: "timestamp", Type: instantType})
	stat := t.Record(
		"type", fileType, "link-count", u64, "size", u64,
		"data-access-timestamp", instant, "data-modification-timestamp", instant, "status-change-timestamp", instant,
	)
	directories := t.Func(nil, t.List(t.Tuple(own, str)))
	register := func(name string, syncFn component.HostFunc, params []component.TypeRef, result component.TypeRef) component.Option {
		asyncFn := func(ctx context.Context, args []component.Value, call *component.AsyncCall) error {
			values, err := syncFn(ctx, args)
			if err != nil {
				return err
			}
			return call.Resolve(values)
		}
		signature := t.Func(params, result)
		signature.Async = true
		return component.WithImportModes(p3Filesystem, "[method]descriptor."+name, syncFn, asyncFn, signature, t.Resolver())
	}
	method := func(name string, fn component.HostFunc, params []component.TypeRef, result component.TypeRef) component.Option {
		return register(name, p3FilesystemResult(fn), params, t.Result(result, errCode))
	}
	relative := func(fn component.HostFunc, paths ...int) component.HostFunc {
		return func(ctx context.Context, args []component.Value) ([]component.Value, error) {
			for _, index := range paths {
				if args[index].(string) == "" {
					return fsFailure(hostFS.ENOENT), nil
				}
			}
			return fn(ctx, args)
		}
	}
	void := component.TypeRef{}
	path := []component.TypeRef{borrow, str}
	options := []component.Option{
		component.WithResourceTag(p3Filesystem, "descriptor", p3Descriptor),
		component.WithResourcesHook(func(resources *component.HandleTable) { state.resources = resources }),
		component.WithHostResourceDtor(p3Descriptor, state.closeDescriptor),
		component.WithImportCustom(p3Preopens, "get-directories", common.getDirectories, directories, t.Resolver()),
		method("open-at", relative(common.openAt, 2), []component.TypeRef{borrow, pathFlags, str, openFlags, descFlags}, own),
		method("get-type", common.getType, []component.TypeRef{borrow}, fileType),
		method("get-flags", common.getFlags, []component.TypeRef{borrow}, descFlags),
		method("stat", common.stat, []component.TypeRef{borrow}, stat),
		method("stat-at", relative(common.statAt, 2), []component.TypeRef{borrow, pathFlags, str}, stat),
		method("metadata-hash", common.hash, []component.TypeRef{borrow}, metadataHashType(t)),
		method("metadata-hash-at", relative(common.hashAt, 2), []component.TypeRef{borrow, pathFlags, str}, metadataHashType(t)),
		method("create-directory-at", relative(ops.createDirectoryAt, 1), path, void),
		method("unlink-file-at", relative(ops.unlinkFileAt, 1), path, void),
		method("remove-directory-at", relative(ops.removeDirectoryAt, 1), path, void),
		method("rename-at", relative(ops.renameAt, 1, 3), []component.TypeRef{borrow, str, borrow, str}, void),
		method("sync", ops.syncFile, []component.TypeRef{borrow}, void),
		method("sync-data", ops.syncData, []component.TypeRef{borrow}, void),
		method("advise", ops.advise, []component.TypeRef{borrow, u64, u64, adviceType(t)}, void),
		method("set-size", ops.setSize, []component.TypeRef{borrow, u64}, void),
		method("set-times", ops.setTimes, []component.TypeRef{borrow, timestamp, timestamp}, void),
		method("set-times-at", relative(ops.setTimesAt, 2), []component.TypeRef{borrow, pathFlags, str, timestamp, timestamp}, void),
		method("link-at", relative(ops.linkAt, 2, 4), []component.TypeRef{borrow, pathFlags, str, borrow, str}, void),
		method("readlink-at", relative(ops.readlinkAt, 1), path, str),
		method("symlink-at", relative(ops.symlinkAt, 1, 2), []component.TypeRef{borrow, str, str}, void),
		register("is-same-object", ops.isSame, []component.TypeRef{borrow, borrow}, component.Prim("bool")),
	}
	return append(options, preview3FileStreams(state, t, borrow, fileType, errCode)...)
}

func p3Case(name string) component.VariantCaseSpec {
	return component.VariantCaseSpec{Name: name}
}

func p3DescriptorTypeValue(kind uint32) component.Value {
	if kind == 0 {
		return component.VariantValue{Disc: 7}
	}
	return component.VariantValue{Disc: kind - 1}
}

func p3FilesystemResult(fn component.HostFunc) component.HostFunc {
	return func(ctx context.Context, args []component.Value) ([]component.Value, error) {
		values, err := fn(ctx, args)
		if err != nil {
			return nil, err
		}
		result := values[0].(component.ResultValue)
		if !result.IsErr {
			return values, nil
		}
		result.Payload = p3FilesystemError(result.Payload.(uint32))
		return []component.Value{result}, nil
	}
}

func p3FilesystemError(code uint32) component.VariantValue {
	switch {
	case code == fsErrWouldBlock:
		code = fsErrCrossDevice // other is the final case after removing would-block
	case code > fsErrWouldBlock:
		code--
	}
	return component.VariantValue{Disc: code}
}
