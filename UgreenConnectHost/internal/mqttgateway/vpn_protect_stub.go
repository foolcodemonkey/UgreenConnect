//go:build !android && !windows

package mqttgateway

import (
	"net"
	"time"
)

func mqttProtectedDialer() *net.Dialer {
	return &net.Dialer{Timeout: 30 * time.Second}
}
