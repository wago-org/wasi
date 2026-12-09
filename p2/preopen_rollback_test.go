package p2

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	component "github.com/wago-org/component-model"
)

type testDescriptorHandles struct {
	next  uint32
	live  map[uint32]uint32
	limit int
}

func (t *testDescriptorHandles) TryNewOwn(_ uint32, rep uint32) (uint32, error) {
	if t.limit != 0 && len(t.live) >= t.limit {
		return 0, fmt.Errorf("test descriptor handle quota reached")
	}
	t.next++
	if t.live == nil {
		t.live = make(map[uint32]uint32)
	}
	t.live[t.next] = rep
	return t.next, nil
}

func (t *testDescriptorHandles) TakeOwn(_ uint32, handle uint32) (uint32, error) {
	rep, ok := t.live[handle]
	if !ok {
		return 0, fmt.Errorf("unknown descriptor handle %d", handle)
	}
	delete(t.live, handle)
	return rep, nil
}

func TestGetDirectoriesRollsBackEarlierDescriptors(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		name        string
		second      string
		limit       uint32
		handleLimit int
	}{
		{"later mount fails", root + "/missing", 2, 0},
		{"descriptor quota fails", root, 1, 0},
		{"handle quota fails", root, 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newFilesystem([]Preopen{
				{GuestPath: "/a", HostPath: root, Read: true},
				{GuestPath: "/z", HostPath: tc.second, Read: true},
			}, Limits{MaxDescriptors: tc.limit})
			defer func() {
				for _, node := range s.descs {
					node.file.Close()
				}
			}()
			handles := &testDescriptorHandles{limit: tc.handleLimit}
			if _, err := s.getDirectories(handles); err == nil {
				t.Fatal("get-directories succeeded despite a later failure")
			}
			if len(s.descs) != 0 || len(handles.live) != 0 {
				t.Fatalf("after failed get-directories: %d descriptors, %d handles remain", len(s.descs), len(handles.live))
			}
		})
	}
}

func TestOpenAtDoesNotCreateWhenHandleTableIsFull(t *testing.T) {
	root := t.TempDir()
	wasm, err := os.ReadFile("testdata/http.wasm")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rt, err := newTestComponentRuntime(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	err = WithInstance(ctx, rt, wasm, Config{}, func(in *component.Instance) error {
		fs, err := prepareFilesystem([]Preopen{{GuestPath: "/", HostPath: root, Read: true, Write: true, MutateDirectory: true}}, Limits{})
		if err != nil {
			return err
		}
		defer fs.closeMounts()
		fs.resources = in.Resources()
		if err := fs.resources.SetLimit(1); err != nil {
			return err
		}
		dirs, err := fs.getDirectories(fs.resources)
		if err != nil {
			return err
		}
		defer fs.rollbackDirectories(dirs, fs.resources, descriptorResource)
		base := dirs[0].([]component.Value)[0].(uint32)
		rep, err := fs.resources.Rep(descriptorResource, base)
		if err != nil {
			return err
		}
		openAt := commonFilesystemBindings(fs, descriptorResource, filesystemEncoding{}).openAt
		args := []component.Value{rep, uint32(0), "new-file", uint32(1), uint32(2)}
		out, err := openAt(ctx, args)
		if err != nil {
			return err
		}
		if !out[0].(component.ResultValue).IsErr {
			t.Fatal("open-at returned a descriptor despite the full handle table")
		}
		if _, err := os.Stat(filepath.Join(root, "new-file")); !os.IsNotExist(err) {
			t.Fatalf("file after rejected open-at: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPreview2OpenAtEnforcesDirectoryDescriptorFlags(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	wasm, err := os.ReadFile("testdata/http.wasm")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rt, err := newTestComponentRuntime(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	err = WithInstance(ctx, rt, wasm, Config{}, func(in *component.Instance) error {
		fs, err := prepareFilesystem([]Preopen{{GuestPath: "/", HostPath: root, Read: true, Write: true, MutateDirectory: true}}, Limits{MaxDescriptors: 2})
		if err != nil {
			return err
		}
		defer fs.closeMounts()
		fs.resources = in.Resources()
		if err := fs.resources.SetLimit(2); err != nil {
			return err
		}
		dirs, err := fs.getDirectories(fs.resources)
		if err != nil {
			return err
		}
		defer fs.rollbackDirectories(dirs, fs.resources, descriptorResource)
		handle := dirs[0].([]component.Value)[0].(uint32)
		base, err := fs.resources.Rep(descriptorResource, handle)
		if err != nil {
			return err
		}
		bindings := commonFilesystemBindings(fs, descriptorResource, filesystemEncoding{})
		const (
			read      = uint32(1)
			write     = uint32(2)
			mutate    = uint32(1 << 5)
			create    = uint32(1)
			directory = uint32(1 << 1)
			truncate  = uint32(1 << 3)
		)
		for _, tc := range []struct {
			name, path       string
			open, descriptor uint32
			code             uint32
		}{
			{"write explicit directory", ".", directory, read | write, fsErrIsDirectory},
			{"write resolved directory", ".", 0, write, fsErrIsDirectory},
			{"directory requirement on file", "file", directory, read | write, fsErrNotDirectory},
			{"directory flag cannot create file", "new", directory | create, write | mutate, fsErrInvalid},
			{"directory flag cannot truncate file", "file", directory | truncate, write | mutate, fsErrInvalid},
		} {
			t.Run(tc.name, func(t *testing.T) {
				out, err := bindings.openAt(ctx, []component.Value{base, uint32(0), tc.path, tc.open, tc.descriptor})
				if err != nil {
					t.Fatal(err)
				}
				got := out[0].(component.ResultValue)
				if !got.IsErr {
					rep, err := fs.resources.TakeOwn(descriptorResource, got.Payload.(uint32))
					if err == nil {
						err = fs.closeDescriptor(ctx, rep)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				if !got.IsErr || got.Payload != tc.code {
					t.Fatalf("open-at returned %+v, want error code %d", got, tc.code)
				}
			})
		}
		if _, err := os.Stat(filepath.Join(root, "new")); !os.IsNotExist(err) {
			t.Fatalf("file after rejected create: %v", err)
		}
		if data, err := os.ReadFile(file); err != nil || string(data) != "original" {
			t.Fatalf("file after rejected truncate: %q, %v", data, err)
		}
		for _, tc := range []struct {
			path string
			want uint32
		}{
			{".", read | mutate},
			{"file", read},
		} {
			t.Run(tc.path, func(t *testing.T) {
				out, err := bindings.openAt(ctx, []component.Value{base, uint32(0), tc.path, uint32(0), read | mutate})
				if err != nil {
					t.Fatal(err)
				}
				got := out[0].(component.ResultValue)
				if got.IsErr {
					t.Fatalf("open %q: %+v", tc.path, got)
				}
				rep, err := fs.resources.TakeOwn(descriptorResource, got.Payload.(uint32))
				if err != nil {
					t.Fatal(err)
				}
				defer fs.closeDescriptor(ctx, rep)
				flags, err := bindings.getFlags(ctx, []component.Value{rep})
				if err != nil || flags[0].(component.ResultValue).Payload != tc.want {
					t.Fatalf("descriptor flags = %v, %v, want %d", flags, err, tc.want)
				}
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
