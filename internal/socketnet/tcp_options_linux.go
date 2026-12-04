package socketnet

import "golang.org/x/sys/unix"

const tcpKeepIdle = unix.TCP_KEEPIDLE

// Linux reports socket buffer capacity including the kernel's bookkeeping.
const tcpBufferScale = 2
