package p2

import (
	"errors"
	"os"

	"github.com/wago-org/wasi/internal/fileio"
)

func linkUnderFollow(oldDir *os.File, oldName string, newDir *os.File, newName string) error {
	if err := validateRelativePath(oldName); err != nil {
		return err
	}
	if err := validateRelativePath(newName); err != nil {
		return err
	}
	err := fileio.LinkAtBeneath(hostFS.Linkat, oldDir, oldName, newDir, newName)
	if errors.Is(err, fileio.DarwinErrNotCapable) {
		return hostFS.EPERM
	}
	return err
}
