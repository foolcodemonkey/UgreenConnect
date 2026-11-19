//go:build windows

package mqttgateway

import (
	"net"
	"time"

	"github.com/oceanbluecloud/UgreenConnect/mihomo-host/internal/physicalnet"
)

func mqttProtectedDialer() *net.Dialer {
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	physicalnet.ConfigureDialer(dialer)
	return dialer
}
