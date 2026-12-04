//go:build !windows || !tinygo

package p2_test

import "os"

func testFileSymlink(target, link string) error { return os.Symlink(target, link) }
