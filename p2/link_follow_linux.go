//go:build linux

package p2

import (
	"os"

	"github.com/wago-org/wasi/internal/fileio"
)

func linkUnderFollow(oldDir *os.File, oldName string, newDir *os.File, newName string) error {
	source, err := openUnderPathFlags(oldDir, oldName, metadataOpenFlags, 0, 1)
	if err != nil {
		return err
	}
	defer source.Close()
	parent, leaf, err := parentUnder(newDir, newName)
	if err != nil {
		return err
	}
	defer parent.Close()

	return fileio.LinkFileAt(source, parent, leaf)
}
