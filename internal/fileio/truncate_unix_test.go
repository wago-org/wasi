//go:build darwin || linux

package fileio

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTruncateKeepsUsingOpenDescriptorAfterRename(t *testing.T) {
	dir := t.TempDir()
	original, moved := filepath.Join(dir, "original"), filepath.Join(dir, "moved")
	file, err := os.Create(original)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := os.Rename(original, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(original, []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Truncate(file, 64); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(moved)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Size(); got != 64 {
		t.Fatalf("renamed file has size %d, want 64", got)
	}
	contents, err := os.ReadFile(original)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != "replacement" {
		t.Fatalf("replacement contents = %q", contents)
	}
}
