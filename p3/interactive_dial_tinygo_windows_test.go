//go:build windows && tinygo

package p3_test

import (
	"context"
	"io"
	"net/netip"

	"github.com/wago-org/wasi/internal/socketnet"
)

func dialInteractive(ctx context.Context, address string) (io.ReadWriteCloser, error) {
	remote, err := netip.ParseAddrPort(address)
	if err != nil {
		return nil, err
	}
	conn, err := socketnet.DialTCP(ctx, netip.AddrPort{}, remote)
	if err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}
	return conn, nil
}
