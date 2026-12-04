//go:build !tinygo || !darwin

package core

import "os"

func invalidateDirectory(file *os.File) error { return file.Close() }
