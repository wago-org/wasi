package p2

import (
	"errors"
	"os"
	"syscall"
)

func readDirectoryEntry(d *directoryStream, _ uint64) (string, uint32, error) {
	if d.file.Fd() == ^uintptr(0) {
		return "", 0, os.ErrClosed
	}
	for {
		entries, err := d.file.Readdir(1)
		if err != nil || len(entries) == 0 {
			return "", 0, err
		}
		entry := entries[0]
		name, kind := entry.Name(), descriptorKind(entry)
		if kind == descriptorSymbolicLink {
			return name, kind, nil
		}
		attrs, ok := entry.Sys().(*syscall.Win32FileAttributeData)
		if !ok || attrs.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
			return name, kind, nil
		}

		// Some filesystems report the reparse attribute without its tag in
		// directory records. Query the entry through the pinned directory.
		info, err := statMetadataLeaf(d.file, name)
		if errors.Is(err, os.ErrNotExist) {
			continue // The entry was removed after enumeration.
		}
		if err != nil {
			return "", 0, err
		}
		return name, descriptorKind(info), nil
	}
}
