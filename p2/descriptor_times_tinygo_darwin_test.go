//go:build darwin && tinygo

package p2

import (
	"os"
	"testing"
	"time"

	"github.com/wago-org/wasi/internal/filetimes"
)

func nativeTimestampControl(file *os.File, access, modification time.Time) error {
	return filetimes.SetFile(file, access, modification)
}

func nativeTimestampRead(t *testing.T, file *os.File) (time.Time, time.Time) {
	t.Helper()
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	_, at, mt, _, _, _ := hostStat(info)
	return at, mt
}
