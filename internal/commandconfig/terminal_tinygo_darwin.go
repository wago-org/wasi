//go:build darwin && tinygo

package commandconfig

import (
	"os"

	"github.com/wago-org/wasi/internal/tinygodarwin"
)

func isTerminal(file *os.File) bool {
	return terminalFD(file, tinygodarwin.IsTerminal)
}
