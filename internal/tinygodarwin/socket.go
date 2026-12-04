//go:build darwin && tinygo

package tinygodarwin

/*
#include <unistd.h>

struct wago_pollfd { int fd; short events; short revents; };
extern int poll(struct wago_pollfd *, unsigned int, int);
extern int socket(int, int, int);
extern int bind(int, const void *, unsigned int);
extern int connect(int, const void *, unsigned int);
extern int listen(int, int);
extern unsigned int if_nametoindex(const char *);
extern int accept(int, void *, unsigned int *);
extern int getsockname(int, void *, unsigned int *);
extern int getpeername(int, void *, unsigned int *);
extern int setsockopt(int, int, int, const void *, unsigned int);
extern int getsockopt(int, int, int, void *, unsigned int *);
extern int shutdown(int, int);
extern long recvfrom(int, void *, unsigned long, int, void *, unsigned int *);
extern long sendto(int, const void *, unsigned long, int, const void *, unsigned int);

static int wago_socket(int domain, int type, int protocol) {
	return socket(domain, type, protocol);
}
static int wago_bind(int fd, const void *addr, unsigned int len) {
	return bind(fd, addr, len);
}
static int wago_connect(int fd, const void *addr, unsigned int len) {
	return connect(fd, addr, len);
}
static int wago_listen(int fd, int backlog) { return listen(fd, backlog); }
static int wago_accept(int fd, void *addr, unsigned int *len) {
	return accept(fd, addr, len);
}
static int wago_getsockname(int fd, void *addr, unsigned int *len) {
	return getsockname(fd, addr, len);
}
static int wago_getpeername(int fd, void *addr, unsigned int *len) {
	return getpeername(fd, addr, len);
}
static int wago_setsockopt_int(int fd, int level, int name, int value) {
	return setsockopt(fd, level, name, &value, sizeof(value));
}
static int wago_getsockopt_int(int fd, int level, int name, int *value) {
	unsigned int len = sizeof(*value);
	return getsockopt(fd, level, name, value, &len);
}
static int wago_shutdown(int fd, int how) { return shutdown(fd, how); }
static int wago_poll_one(int fd, short events, int timeout, short *revents) {
	struct wago_pollfd item = {fd, events, 0};
	int result = poll(&item, 1, timeout);
	*revents = item.revents;
	return result;
}
static int wago_poll_many(struct wago_pollfd *fds, unsigned int count, int timeout) {
	return poll(fds, count, timeout);
}
static long wago_socket_read(int fd, void *buf, unsigned long len) {
	return read(fd, buf, len);
}
static long wago_socket_send(int fd, const void *buf, unsigned long len, int flags) {
	(void)flags;
	return write(fd, buf, len);
}
static long wago_recvfrom(int fd, void *buf, unsigned long len, int flags,
		void *addr, unsigned int *addrlen) {
	return recvfrom(fd, buf, len, flags, addr, addrlen);
}
static long wago_sendto(int fd, const void *buf, unsigned long len, int flags,
		const void *addr, unsigned int addrlen) {
	return sendto(fd, buf, len, flags, addr, addrlen);
}
*/
import "C"

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

func InterfaceIndex(name string) (uint32, error) {
	path, err := pathBytes(name)
	if err != nil {
		return 0, err
	}
	index := uint32(C.if_nametoindex(pathPtr(path)))
	if index == 0 {
		return 0, unix.ENODEV
	}
	return index, nil
}

func Socket(domain, kind, protocol int) (int, error) {
	fd := int(C.wago_socket(C.int(domain), C.int(kind), C.int(protocol)))
	if fd < 0 {
		return -1, errno()
	}
	return fd, nil
}

func CloseOnExec(fd int) error {
	flags, err := FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	if err != nil {
		return err
	}
	_, err = FcntlInt(uintptr(fd), unix.F_SETFD, flags|unix.FD_CLOEXEC)
	return err
}

func SetNonblock(fd int, enabled bool) error {
	flags, err := FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		return err
	}
	if enabled {
		flags |= unix.O_NONBLOCK
	} else {
		flags &^= unix.O_NONBLOCK
	}
	_, err = FcntlInt(uintptr(fd), unix.F_SETFL, flags)
	return err
}

func SetsockoptInt(fd, level, name, value int) error {
	if C.wago_setsockopt_int(C.int(fd), C.int(level), C.int(name), C.int(value)) < 0 {
		return errno()
	}
	return nil
}

func GetsockoptInt(fd, level, name int) (int, error) {
	var value C.int
	if C.wago_getsockopt_int(C.int(fd), C.int(level), C.int(name), &value) < 0 {
		return 0, errno()
	}
	return int(value), nil
}

func rawSockaddr(addr unix.Sockaddr) (unix.RawSockaddrAny, C.uint, error) {
	var raw unix.RawSockaddrAny
	switch addr := addr.(type) {
	case *unix.SockaddrInet4:
		if addr.Port < 0 || addr.Port > 65535 {
			return raw, 0, syscall.EINVAL
		}
		value := (*unix.RawSockaddrInet4)(unsafe.Pointer(&raw))
		value.Len = uint8(unsafe.Sizeof(*value))
		value.Family = unix.AF_INET
		value.Port = uint16(addr.Port>>8) | uint16(addr.Port&0xff)<<8
		value.Addr = addr.Addr
		return raw, C.uint(value.Len), nil
	case *unix.SockaddrInet6:
		if addr.Port < 0 || addr.Port > 65535 {
			return raw, 0, syscall.EINVAL
		}
		value := (*unix.RawSockaddrInet6)(unsafe.Pointer(&raw))
		value.Len = uint8(unsafe.Sizeof(*value))
		value.Family = unix.AF_INET6
		value.Port = uint16(addr.Port>>8) | uint16(addr.Port&0xff)<<8
		value.Addr = addr.Addr
		value.Scope_id = addr.ZoneId
		return raw, C.uint(value.Len), nil
	default:
		return raw, 0, syscall.EAFNOSUPPORT
	}
}

func decodeSockaddr(raw *unix.RawSockaddrAny) (unix.Sockaddr, error) {
	switch raw.Addr.Family {
	case unix.AF_INET:
		value := (*unix.RawSockaddrInet4)(unsafe.Pointer(raw))
		return &unix.SockaddrInet4{
			Port: int(value.Port>>8) | int(value.Port&0xff)<<8,
			Addr: value.Addr,
		}, nil
	case unix.AF_INET6:
		value := (*unix.RawSockaddrInet6)(unsafe.Pointer(raw))
		return &unix.SockaddrInet6{
			Port:   int(value.Port>>8) | int(value.Port&0xff)<<8,
			Addr:   value.Addr,
			ZoneId: value.Scope_id,
		}, nil
	default:
		return nil, syscall.EAFNOSUPPORT
	}
}

func Bind(fd int, addr unix.Sockaddr) error {
	raw, size, err := rawSockaddr(addr)
	if err != nil {
		return err
	}
	if C.wago_bind(C.int(fd), unsafe.Pointer(&raw), size) < 0 {
		return errno()
	}
	return nil
}

func Connect(fd int, addr unix.Sockaddr) error {
	raw, size, err := rawSockaddr(addr)
	if err != nil {
		return err
	}
	if C.wago_connect(C.int(fd), unsafe.Pointer(&raw), size) < 0 {
		return errno()
	}
	return nil
}

func Getsockname(fd int) (unix.Sockaddr, error) {
	var raw unix.RawSockaddrAny
	size := C.uint(unsafe.Sizeof(raw))
	if C.wago_getsockname(C.int(fd), unsafe.Pointer(&raw), &size) < 0 {
		return nil, errno()
	}
	return decodeSockaddr(&raw)
}

func Getpeername(fd int) (unix.Sockaddr, error) {
	var raw unix.RawSockaddrAny
	size := C.uint(unsafe.Sizeof(raw))
	if C.wago_getpeername(C.int(fd), unsafe.Pointer(&raw), &size) < 0 {
		return nil, errno()
	}
	return decodeSockaddr(&raw)
}

func Listen(fd, backlog int) error {
	if C.wago_listen(C.int(fd), C.int(backlog)) < 0 {
		return errno()
	}
	return nil
}

func Accept(fd int) (int, unix.Sockaddr, error) {
	var raw unix.RawSockaddrAny
	size := C.uint(unsafe.Sizeof(raw))
	accepted := int(C.wago_accept(C.int(fd), unsafe.Pointer(&raw), &size))
	if accepted < 0 {
		return -1, nil, errno()
	}
	addr, err := decodeSockaddr(&raw)
	if err != nil {
		Close(accepted)
		return -1, nil, err
	}
	return accepted, addr, nil
}

func Poll(fd int, events int16, timeout int) (int16, error) {
	var revents C.short
	result := int(C.wago_poll_one(C.int(fd), C.short(events), C.int(timeout), &revents))
	if result < 0 {
		return 0, errno()
	}
	return int16(revents), nil
}

func PollDescriptors(fds []unix.PollFd, timeout int) (int, error) {
	var data *C.struct_wago_pollfd
	if len(fds) != 0 {
		data = (*C.struct_wago_pollfd)(unsafe.Pointer(unsafe.SliceData(fds)))
	}
	result := int(C.wago_poll_many(data, C.uint(len(fds)), C.int(timeout)))
	if result < 0 {
		return 0, errno()
	}
	return result, nil
}

func ReadSocket(fd int, buf []byte) (int, error) {
	var data unsafe.Pointer
	if len(buf) != 0 {
		data = unsafe.Pointer(unsafe.SliceData(buf))
	}
	result := int(C.wago_socket_read(C.int(fd), data, C.ulong(len(buf))))
	if result < 0 {
		return 0, errno()
	}
	return result, nil
}

func SendSocket(fd int, buf []byte, flags int) (int, error) {
	var data unsafe.Pointer
	if len(buf) != 0 {
		data = unsafe.Pointer(unsafe.SliceData(buf))
	}
	result := int(C.wago_socket_send(C.int(fd), data, C.ulong(len(buf)), C.int(flags)))
	if result < 0 {
		return 0, errno()
	}
	return result, nil
}

func Recvfrom(fd int, buf []byte, flags int) (int, unix.Sockaddr, error) {
	var data unsafe.Pointer
	if len(buf) != 0 {
		data = unsafe.Pointer(unsafe.SliceData(buf))
	}
	var raw unix.RawSockaddrAny
	size := C.uint(unsafe.Sizeof(raw))
	result := int(C.wago_recvfrom(C.int(fd), data, C.ulong(len(buf)), C.int(flags), unsafe.Pointer(&raw), &size))
	if result < 0 {
		return 0, nil, errno()
	}
	if size == 0 {
		return result, nil, nil
	}
	addr, err := decodeSockaddr(&raw)
	if err != nil {
		return 0, nil, err
	}
	return result, addr, nil
}

func Sendto(fd int, buf []byte, flags int, addr unix.Sockaddr) error {
	var data unsafe.Pointer
	if len(buf) != 0 {
		data = unsafe.Pointer(unsafe.SliceData(buf))
	}
	var raw unix.RawSockaddrAny
	var address unsafe.Pointer
	var size C.uint
	var err error
	if addr != nil {
		raw, size, err = rawSockaddr(addr)
		if err != nil {
			return err
		}
		address = unsafe.Pointer(&raw)
	}
	if C.wago_sendto(C.int(fd), data, C.ulong(len(buf)), C.int(flags), address, size) < 0 {
		return errno()
	}
	return nil
}

func Shutdown(fd, how int) error {
	if C.wago_shutdown(C.int(fd), C.int(how)) < 0 {
		return errno()
	}
	return nil
}
