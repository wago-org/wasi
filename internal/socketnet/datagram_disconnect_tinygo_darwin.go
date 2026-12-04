//go:build tinygo && darwin

package socketnet

/*
#include <errno.h>

// TinyGo's macOS SDK omits sys/socket.h. Use Darwin's sockaddr ABI.
extern int connect(int fd, const void *addr, unsigned int len);

static int wasi_udp_disconnect(int fd) {
	const unsigned char addr[16] = {sizeof(addr), 0};
	return connect(fd, &addr, sizeof(addr)) == 0 ? 0 : errno;
}
*/
import "C"

import "golang.org/x/sys/unix"

func disconnectDatagram(fd int) error {
	if err := C.wasi_udp_disconnect(C.int(fd)); err != 0 {
		return unix.Errno(err)
	}
	return nil
}
