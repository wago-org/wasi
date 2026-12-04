//go:build darwin || linux

package p2

import (
	"io/fs"
	"os"
	"time"

	component "github.com/wago-org/component-model"
)

func setDescriptorTimes(file *os.File, access, modification component.Value, now func() time.Time) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	at, mt, changed, err := requestedTimes(access, modification, info, now)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	return setFileTimes(file, at, mt)
}

func requestedTimes(access, modification component.Value, info fs.FileInfo, now func() time.Time) (time.Time, time.Time, bool, error) {
	at, changeAccess, err := requestedTimestamp(access, now)
	if err != nil {
		return time.Time{}, time.Time{}, false, err
	}
	mt, changeModification, err := requestedTimestamp(modification, now)
	if err != nil {
		return time.Time{}, time.Time{}, false, err
	}
	if !changeAccess || !changeModification {
		_, currentAccess, currentModification, _, _, _ := hostStat(info)
		if !changeAccess {
			at = currentAccess
		}
		if !changeModification {
			mt = currentModification
		}
	}
	return at, mt, changeAccess || changeModification, nil
}
