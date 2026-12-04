//go:build darwin || linux || windows

package core

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPathLinkFollowsConfinedSource(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newTestPlugin(t, Config{Mounts: []Preopen{{GuestPath: "/data", HostPath: root, Read: true, Write: true, MutateDirectory: true}}})
	t.Cleanup(e.closeAll)
	link := func(source, destination string) uint64 {
		mem, result := []byte(source+destination), []uint64{999}
		e.pathLink(testModule{mem}, []uint64{3, 1, 0, uint64(len(source)), 3, uint64(len(source)), uint64(len(destination))}, result)
		return result[0]
	}
	if code := link("file", "direct"); code != wasiOK {
		t.Fatalf("regular source: errno %d", code)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"alias": "file", "outside": outside} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlink creation unsupported: %v", err)
			}
			t.Fatal(err)
		}
	}
	if code := link("alias", "linked"); code != wasiOK {
		t.Fatalf("symlink to a confined file: errno %d", code)
	}
	source, err := os.Stat(filepath.Join(root, "file"))
	if err != nil {
		t.Fatal(err)
	}
	linked, err := os.Lstat(filepath.Join(root, "linked"))
	if err != nil || !linked.Mode().IsRegular() || !os.SameFile(source, linked) {
		t.Fatalf("destination does not link the resolved source: %v, %v", linked, err)
	}
	if code := link("outside", "escaped"); code != wasiENotcapable {
		t.Fatalf("symlink outside the preopen: errno %d, want %d", code, wasiENotcapable)
	}
	if _, err := os.Lstat(filepath.Join(root, "escaped")); !os.IsNotExist(err) {
		t.Fatalf("failed link created destination: %v", err)
	}
}
