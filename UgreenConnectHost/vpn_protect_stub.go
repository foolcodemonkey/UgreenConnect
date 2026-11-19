//go:build !android

package main

import "net"

func maybeProtectDialer(dialer *net.Dialer) {}
