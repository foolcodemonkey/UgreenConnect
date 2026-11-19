package main

import (
	"context"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/oceanbluecloud/UgreenConnect/mihomo-host/internal/physicalnet"
)

var physicalBypassLogOnce sync.Map

func logPhysicalBypassConn(kind string, conn net.Conn) {
	if conn == nil || conn.LocalAddr() == nil || conn.RemoteAddr() == nil {
		return
	}
	local := conn.LocalAddr().String()
	if host, _, err := net.SplitHostPort(local); err == nil {
		local = strings.Trim(host, "[]")
	}
	key := kind + "|" + local + "|" + conn.RemoteAddr().String()
	if _, loaded := physicalBypassLogOnce.LoadOrStore(key, struct{}{}); loaded {
		return
	}
	hostInfof("host physical bypass active: kind=%s local=%s remote=%s", kind, conn.LocalAddr(), conn.RemoteAddr())
}

func androidFallbackDNSServer() string {
	if v := strings.TrimSpace(os.Getenv("UGREENCONNECT_DNS_SERVER")); v != "" {
		return v
	}
	return "8.8.8.8"
}

// outboundControlPlaneDNSDial is the DNS dial function used by the Windows
// outbound dialer. It routes control-plane DNS queries through the physical
// adapter DNS servers, bypassing TUN/Meta virtual DNS addresses.
//
// When the TUN is active, sing-tun can make its virtual DNS gateway the
// highest-priority system resolver. Host DNS must therefore use the physical
// adapter's DNS servers and bind each socket to the selected physical interface.
func outboundControlPlaneDNSDial(ctx context.Context, network, address string) (net.Conn, error) {
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		port = "53"
	}
	var lastErr error
	for _, candidate := range controlPlaneDNSServers(ctx) {
		addr, ok := parseSystemDNSAddr(candidate)
		if !ok {
			continue
		}
		conn, dialErr := physicalnet.DialContext(ctx, network, net.JoinHostPort(addr.String(), port), 10*time.Second, 30*time.Second)
		if dialErr == nil {
			logPhysicalBypassConn("dns", conn)
			return conn, nil
		}
		lastErr = dialErr
	}
	if lastErr != nil {
		return nil, lastErr
	}
	// all candidates unreachable — fall back to the original address
	conn, err := physicalnet.DialContext(ctx, network, address, 10*time.Second, 30*time.Second)
	if err == nil {
		logPhysicalBypassConn("dns-fallback", conn)
	}
	return conn, err
}

func androidDNSDial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if host == "127.0.0.1" || host == "::1" || host == "localhost" {
		host = androidFallbackDNSServer()
		address = net.JoinHostPort(host, port)
	}
	var d net.Dialer
	return d.DialContext(ctx, network, address)
}

func newOutboundDialer() *net.Dialer {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	physicalnet.ConfigureDialer(dialer)
	switch runtime.GOOS {
	case "android":
		// CGO_ENABLED=0 Android builds cannot use Bionic resolver; Go reads
		// resolv.conf nameserver [::1]:53 which is unreachable in the host process.
		dialer.Resolver = &net.Resolver{
			PreferGo: true,
			Dial:     androidDNSDial,
		}
		// Android VPN protect: hook dialer to bypass VPN loop for management connections
		maybeProtectDialer(dialer)
	case "windows":
		// Resolve through physical-adapter DNS and bind both DNS and business
		// sockets to that adapter. The generated Core config has no portable
		// process-exclusion contract on Windows.
		dialer.Resolver = &net.Resolver{
			PreferGo: true,
			Dial:     outboundControlPlaneDNSDial,
		}
	}
	return dialer
}

func outboundControlPlaneDialContext(dialer *net.Dialer) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dialer.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		if err := physicalnet.ValidateConn(conn); err != nil {
			return nil, err
		}
		logPhysicalBypassConn("control-plane", conn)
		return conn, nil
	}
}

var lookupControlPlaneIPAddr = func(ctx context.Context, domain string) ([]net.IPAddr, error) {
	resolver := &net.Resolver{PreferGo: true, Dial: outboundControlPlaneDNSDial}
	return resolver.LookupIPAddr(ctx, domain)
}

func newBusinessHTTPTransport(responseHeaderTimeout time.Duration) *http.Transport {
	dialer := newOutboundDialer()
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           outboundControlPlaneDialContext(dialer),
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: responseHeaderTimeout,
		ExpectContinueTimeout: 1 * time.Second,
		ForceAttemptHTTP2:     true,
	}
}

func newBusinessHTTPClient(timeout time.Duration) *http.Client {
	headerTimeout := timeout
	if headerTimeout <= 0 {
		headerTimeout = 10 * time.Second
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: newBusinessHTTPTransport(headerTimeout),
	}
}

func (s *supervisor) outboundHTTPClient() *http.Client {
	if s.outboundHTTP != nil {
		return s.outboundHTTP
	}
	return newBusinessHTTPClient(s.cfg.businessAPITimeout)
}
