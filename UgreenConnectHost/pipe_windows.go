//go:build windows

package main

import (
	"context"
	"net"

	"github.com/metacubex/wireguard-go/ipc/namedpipe"
)

func dialPipe(ctx context.Context, pipePath string) (net.Conn, error) {
	return namedpipe.DialContext(ctx, pipePath)
}
