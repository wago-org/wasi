//go:build windows

package p2

import (
	"os"
	"time"

	component "github.com/wago-org/component-model"
)

func platformSetTimesUnderPathFlags(dir *os.File, name string, follow bool, access, modification component.Value, now func() time.Time) error {
	f, err := platformOpenUnderPathFlags(dir, name, metadataOpenFlags|hostFS.O_WRITE_ATTRIBUTES, 0, follow)
	if err != nil {
		return err
	}
	defer f.Close()
	return setDescriptorTimes(f, access, modification, now)
}

func setDescriptorTimes(f *os.File, access, modification component.Value, now func() time.Time) error {
	if f.Fd() == ^uintptr(0) {
		return os.ErrClosed
	}
	atime, changeAccess, err := requestedTimestamp(access, now)
	if err != nil {
		return err
	}
	mtime, changeModification, err := requestedTimestamp(modification, now)
	if err != nil {
		return err
	}
	var at, mt *time.Time
	if changeAccess {
		at = &atime
	}
	if changeModification {
		mt = &mtime
	}
	return setFileTimeFields(f, at, mt)
}
