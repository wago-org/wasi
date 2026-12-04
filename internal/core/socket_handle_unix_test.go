//go:build linux || (darwin && !tinygo)

package core

import (
	"errors"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"
)

func TestPreopenedSocketHandleRejectsTruncatedDescriptor(t *testing.T) {
	if strconv.IntSize < 64 {
		t.Skip("requires a handle wider than a Unix file descriptor")
	}
	socket, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(socket)
	wrapped := uintptr(uint64(socket) | 1<<32)
	entry, err := openSocketHandle(func() (uintptr, error) { return wrapped, nil })
	if entry != nil || !errors.Is(err, unix.EBADF) {
		t.Fatalf("wide handle returned %+v, %v", entry, err)
	}
	if _, err := unix.FcntlInt(uintptr(socket), unix.F_GETFD, 0); err != nil {
		t.Fatalf("rejecting the wide handle touched the original descriptor: %v", err)
	}
}

func TestPreopenedSocketHandleOwnership(t *testing.T) {
	for _, tc := range []string{"success", "rollback"} {
		t.Run(tc, func(t *testing.T) {
			socket, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, 0)
			if err != nil {
				t.Fatal(err)
			}
			opener := func() (uintptr, error) { return uintptr(socket), nil }
			plugin := Plugin{cfg: Config{SocketHandles: []SocketHandleOpener{opener}}}
			failure := errors.New("failed to open the second socket")
			if tc == "rollback" {
				plugin.cfg.SocketHandles = append(plugin.cfg.SocketHandles, func() (uintptr, error) { return 0, failure })
			}

			fs, err := plugin.makeFS(true)
			if tc == "success" {
				if err != nil {
					t.Fatal(err)
				}
				defer closeFS(fs)
				if fs.fds[3].socketType != filetypeSocketDgram {
					t.Fatal("native handle did not register a datagram descriptor")
				}
				flags, err := unix.FcntlInt(uintptr(socket), unix.F_GETFD, 0)
				if err != nil || flags&unix.FD_CLOEXEC == 0 {
					t.Fatalf("socket flags = %#x, %v; want close-on-exec", flags, err)
				}
				closeFS(fs)
			} else if !errors.Is(err, failure) {
				t.Fatalf("preopen error = %v, want %v", err, failure)
			}
			if _, err := unix.FcntlInt(uintptr(socket), unix.F_GETFD, 0); !errors.Is(err, unix.EBADF) {
				t.Fatalf("socket handle is still open after cleanup: %v", err)
			}
		})
	}
}
