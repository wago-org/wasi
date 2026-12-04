//go:build darwin || linux || windows

package p2

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	component "github.com/wago-org/component-model"
)

func TestLinkAtPathFlags(t *testing.T) {
	for _, preview3 := range []bool{false, true} {
		t.Run(fmt.Sprintf("preview3=%v", preview3), func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "source"), []byte("contents"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("source", filepath.Join(root, "alias")); err != nil {
				if runtime.GOOS == "windows" {
					t.Skipf("symlink creation unsupported: %v", err)
				}
				t.Fatal(err)
			}
			outside := filepath.Join(t.TempDir(), "outside")
			if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(root, "outside")); err != nil {
				t.Fatal(err)
			}
			base, err := openPreopenDirectory(root, true)
			if err != nil {
				t.Fatal(err)
			}
			defer base.Close()
			const dir = uint32(1)
			state := &filesystemState{descs: map[uint32]*descriptorNode{
				dir: {file: base, isDir: true, flags: 1<<5 | 3},
			}}
			linkAt := commonFilesystemOperations(state, preview3).linkAt
			link := func(name string, flags uint32, dest string) component.ResultValue {
				t.Helper()
				result, err := linkAt(context.Background(), []component.Value{dir, flags, name, dir, dest})
				if err != nil || len(result) != 1 {
					t.Fatalf("link-at: %v, %v", result, err)
				}
				return result[0].(component.ResultValue)
			}
			if result := link("alias", 0, "link-itself"); result.IsErr {
				t.Fatalf("link without following: %v", result.Payload)
			}
			if target, err := os.Readlink(filepath.Join(root, "link-itself")); err != nil || target != "source" {
				t.Fatalf("unfollowed link target = %q, %v", target, err)
			}
			if result := link("alias", 1, "link-target"); result.IsErr {
				t.Fatalf("link with follow: %v", result.Payload)
			}
			if result := link("alias", 1, "link-target"); !result.IsErr || result.Payload != fsErrExist {
				t.Fatalf("link with an existing destination: %+v", result)
			}
			if result := link("outside", 1, "blocked"); !result.IsErr || result.Payload != fsErrNotPermitted {
				t.Fatalf("following a target beyond the preopen: %+v", result)
			}
			if err := os.Symlink(filepath.Dir(outside), filepath.Join(root, "outside-dir")); err != nil {
				t.Fatal(err)
			}
			if result := link("alias", 1, "outside-dir/blocked"); !result.IsErr || result.Payload != fsErrNotPermitted {
				t.Fatalf("linking into a destination beyond the preopen: %+v", result)
			}
			if _, err := os.Lstat(filepath.Join(filepath.Dir(outside), "blocked")); !os.IsNotExist(err) {
				t.Fatalf("failed link created a destination outside the preopen: %v", err)
			}
			if err := os.Symlink("missing", filepath.Join(root, "dangling")); err != nil {
				t.Fatal(err)
			}
			if result := link("dangling", 1, "blocked"); !result.IsErr || result.Payload != fsErrNoEntry {
				t.Fatalf("following a dangling symlink: %+v", result)
			}
			if result := link("alias", 2, "blocked"); !result.IsErr || result.Payload != fsErrInvalid {
				t.Fatalf("link with an unknown flag: %+v", result)
			}
			if _, err := os.Lstat(filepath.Join(root, "blocked")); !os.IsNotExist(err) {
				t.Fatalf("failed link created a destination: %v", err)
			}
			if err := os.Remove(filepath.Join(root, "source")); err != nil {
				t.Fatal(err)
			}
			if data, err := os.ReadFile(filepath.Join(root, "link-target")); err != nil || string(data) != "contents" {
				t.Fatalf("linked file after source removal = %q, %v", data, err)
			}
		})
	}
}
