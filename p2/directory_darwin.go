//go:build darwin && (go1.27 || tinygo)

package p2

import "os"

func readDirectoryEntry(d *directoryStream, _ uint64) (string, uint32, error) {
	// TinyGo's native ReadDir assumes its internal handle is still open.
	if d.file.Fd() == ^uintptr(0) {
		return "", 0, os.ErrClosed
	}
	entries, err := d.file.ReadDir(1)
	if err != nil || len(entries) == 0 {
		return "", 0, err
	}
	entry := entries[0]
	return entry.Name(), descriptorModeKind(entry.Type()), nil
}
