//go:build !tinygo && (darwin || linux || windows)

package commandconfig

import "os"

func terminalFD(file *os.File, check func(uintptr) bool) bool {
	conn, err := file.SyscallConn()
	if err != nil {
		return false
	}
	var found bool
	err = conn.Control(func(fd uintptr) { found = check(fd) })
	return err == nil && found
}
