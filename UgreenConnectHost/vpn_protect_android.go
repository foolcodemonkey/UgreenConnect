//go:build android

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const envVPNProtectSocket = "UGREENCONNECT_VPN_PROTECT_SOCKET"

func maybeProtectDialer(dialer *net.Dialer) {
	socketName := strings.TrimSpace(os.Getenv(envVPNProtectSocket))
	if socketName == "" {
		return
	}
	prevControlContext := dialer.ControlContext
	prevControl := dialer.Control
	dialer.ControlContext = func(ctx context.Context, network, address string, c syscall.RawConn) (err error) {
		if prevControlContext != nil {
			if err = prevControlContext(ctx, network, address, c); err != nil {
				return err
			}
		} else if prevControl != nil {
			if err = prevControl(network, address, c); err != nil {
				return err
			}
		}
		return protectRawConn(socketName, c)
	}
}

func protectRawConn(socketName string, c syscall.RawConn) error {
	var protectErr error
	if err := c.Control(func(fd uintptr) {
		protectErr = sendProtectFD(socketName, int(fd))
	}); err != nil {
		return err
	}
	return protectErr
}

func sendProtectFD(socketName string, fd int) error {
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: "@" + socketName, Net: "unix"})
	if err != nil {
		if shouldIgnoreProtectErr(err) {
			return nil
		}
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, _, err = conn.WriteMsgUnix([]byte{'P'}, unix.UnixRights(fd), nil); err != nil {
		return err
	}
	reply := []byte{1}
	if _, err = conn.Read(reply); err != nil {
		return err
	}
	if reply[0] != 0 {
		return fmt.Errorf("vpn protect rejected fd, ack=%d", reply[0])
	}
	return nil
}

func shouldIgnoreProtectErr(err error) bool {
	return errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED)
}
