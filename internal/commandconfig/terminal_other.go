//go:build !darwin && !linux && !windows

package commandconfig

import "os"

func isTerminal(*os.File) bool { return false }
