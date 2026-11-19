package physicalnet

import (
	"context"
	"net"
	"time"
)

func DialContext(ctx context.Context, network, address string, timeout, keepAlive time.Duration) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: keepAlive}
	ConfigureDialer(dialer)
	conn, err := dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	if err := ValidateConn(conn); err != nil {
		return nil, err
	}
	return conn, nil
}
