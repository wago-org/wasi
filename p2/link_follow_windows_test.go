//go:build windows

package p2

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsLinkAtFollowsSource(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "source"), []byte("contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	base, err := openPreopenDirectory(root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	if err := linkUnder(base, "source", 1, base, "direct"); err != nil {
		t.Fatalf("link an ordinary source with the follow flag: %v", err)
	}
	if err := hostFS.Symlinkat("source", int(base.Fd()), "alias"); err != nil {
		if errors.Is(err, windows.ERROR_NOT_SUPPORTED) {
			t.Skip("host does not support Windows symbolic links")
		}
		t.Fatal(err)
	}
	if err := linkUnder(base, "alias", 1, base, "linked"); err != nil {
		t.Fatalf("link the resolved source: %v", err)
	}
	source, err := os.Stat(filepath.Join(root, "source"))
	if err != nil {
		t.Fatal(err)
	}
	linked, err := os.Lstat(filepath.Join(root, "linked"))
	if err != nil {
		t.Fatal(err)
	}
	if !linked.Mode().IsRegular() || !os.SameFile(source, linked) {
		t.Fatal("link does not refer to the resolved source file")
	}
}

func TestWindowsLinkAtRejectsNonLeafDestination(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "source"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	base, err := openPreopenDirectory(root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	for _, flags := range []uint32{0, 1} {
		if err := linkUnder(base, "source", flags, base, `nested\linked`); err == nil || fsError(err) != fsErrInvalid {
			t.Fatalf("link with lookup flags %#x and a non-leaf destination = %v, want invalid", flags, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, "nested", "linked")); !os.IsNotExist(err) {
		t.Fatalf("link was created: %v", err)
	}
}
