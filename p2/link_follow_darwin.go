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
	if errors.Is(err, hostFS.EINVAL) || errors.Is(err, hostFS.ENOTSUP) {
		newParent, newLeaf, parentErr := parentUnder(newDir, newName)
		if parentErr != nil {
			return parentErr
		}
		defer newParent.Close()
		_, err = walkUnder(oldDir, oldName, 0, 0, true, func(parent *os.File, leaf string) (os.FileInfo, error) {
			info, statErr := statMetadataLeaf(parent, leaf)
			if statErr != nil || info.Mode()&os.ModeSymlink != 0 {
				return info, statErr
			}
			// The symlink-aware walk reached a real source leaf. Never give
			// linkat permission to follow a racing replacement symlink.
			return info, hostFS.Linkat(int(parent.Fd()), leaf, int(newParent.Fd()), newLeaf, 0)
		})
		return err
	}
	if errors.Is(err, fileio.DarwinErrNotCapable) {
		return hostFS.EPERM
	}
	return err
}
