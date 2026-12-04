//go:build darwin && tinygo

package core

import (
	"os"

	"github.com/wago-org/wasi/internal/tinygodarwin"
)

func invalidateDirectory(file *os.File) error {
	return tinygodarwin.Close(int(file.Fd()))
}
