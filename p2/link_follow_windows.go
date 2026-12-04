//go:build windows

package p2

import (
	"os"

	"github.com/wago-org/wasi/internal/winfs"
	"golang.org/x/sys/windows"
)

func linkUnderFollow(oldDir *os.File, oldName string, newDir *os.File, newName string) error {
	source, err := openUnderPathFlags(oldDir, oldName, metadataOpenFlags|hostFS.O_WRITE_ATTRIBUTES, 0, 1)
	if err != nil {
		return err
	}
	defer source.Close()
	parent, leaf, err := parentUnder(newDir, newName)
	if err != nil {
		return err
	}
	defer parent.Close()

	return winfs.LinkHandleAt(windows.Handle(source.Fd()), windows.Handle(parent.Fd()), leaf)
}
