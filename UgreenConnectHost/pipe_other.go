//go:build !windows

package main

import (
	"context"
	"errors"
	"net"
)

func dialPipe(_ context.Context, _ string) (net.Conn, error) {
	return nil, errors.New("pipe controller is only supported on windows")
}
