//go:build !windows

package physicalnet

import (
	"net"
)

func ConfigureDialer(_ *net.Dialer) {}

func ValidateConn(_ net.Conn) error { return nil }
