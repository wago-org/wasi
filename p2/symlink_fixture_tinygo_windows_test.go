//go:build tinygo

package p2_test

import (
	"errors"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func testFileSymlink(target, link string) error {
	const allowUnprivilegedCreate = 2 // SYMBOLIC_LINK_FLAG_ALLOW_UNPRIVILEGED_CREATE
	destination, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(destination)
	if err != nil {
		return err
	}
	from, err := windows.UTF16PtrFromString(filepath.Clean(link))
	if err != nil {
		return err
	}
	err = windows.CreateSymbolicLink(from, to, allowUnprivilegedCreate)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		err = windows.CreateSymbolicLink(from, to, 0)
	}
	return err
}
