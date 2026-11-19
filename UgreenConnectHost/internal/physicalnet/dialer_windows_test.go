//go:build windows

package physicalnet

import (
	"io"
	"net"
	"testing"
	"time"
)

type validationConn struct {
	local  net.Addr
	remote net.Addr
	closed bool
}

func (c *validationConn) Read([]byte) (int, error)         { return 0, io.EOF }
func (c *validationConn) Write(p []byte) (int, error)      { return len(p), nil }
func (c *validationConn) Close() error                     { c.closed = true; return nil }
func (c *validationConn) LocalAddr() net.Addr              { return c.local }
func (c *validationConn) RemoteAddr() net.Addr             { return c.remote }
func (c *validationConn) SetDeadline(time.Time) error      { return nil }
func (c *validationConn) SetReadDeadline(time.Time) error  { return nil }
func (c *validationConn) SetWriteDeadline(time.Time) error { return nil }

func TestValidateConnRejectsTunLocalAddress(t *testing.T) {
	conn := &validationConn{
		local:  &net.TCPAddr{IP: net.ParseIP("100.63.1.46"), Port: 51000},
		remote: &net.TCPAddr{IP: net.ParseIP("112.74.102.10"), Port: 8883},
	}

	if err := ValidateConn(conn); err == nil {
		t.Fatal("TUN-local Host connection unexpectedly accepted")
	}
	if !conn.closed {
		t.Fatal("invalid TUN-local connection was not closed")
	}
}

func TestValidateConnAcceptsPhysicalLocalAddress(t *testing.T) {
	conn := &validationConn{
		local:  &net.TCPAddr{IP: net.ParseIP("192.168.1.20"), Port: 51000},
		remote: &net.TCPAddr{IP: net.ParseIP("112.74.102.10"), Port: 8883},
	}

	if err := ValidateConn(conn); err != nil {
		t.Fatalf("physical Host connection rejected: %v", err)
	}
	if conn.closed {
		t.Fatal("valid physical connection was closed")
	}
}

func TestValidateConnClosesConnectionWithInvalidLocalAddress(t *testing.T) {
	conn := &validationConn{
		local:  invalidValidationAddr("not-an-ip"),
		remote: &net.TCPAddr{IP: net.ParseIP("112.74.102.10"), Port: 8883},
	}

	if err := ValidateConn(conn); err == nil {
		t.Fatal("connection with invalid local address unexpectedly accepted")
	}
	if !conn.closed {
		t.Fatal("connection with invalid local address was not closed")
	}
}

type invalidValidationAddr string

func (a invalidValidationAddr) Network() string { return "invalid" }
func (a invalidValidationAddr) String() string  { return string(a) }
