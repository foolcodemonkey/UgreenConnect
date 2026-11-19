package main

import (
	"context"
	"net"
	"runtime"
	"strconv"
	"testing"
)

func TestNewOutboundDialerInstallsWindowsPhysicalBypass(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows socket binding only")
	}
	dialer := newOutboundDialer()
	if dialer.ControlContext == nil {
		t.Fatal("outbound dialer has no Windows physical-interface binding")
	}
}

func TestOutboundControlPlaneDNSDialUsesPhysicalDNSInsteadOfTUNVirtualDNS(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	origDiscover := discoverSystemDNSServers
	origFallback := controlPlaneDNSFallbackCandidates
	discoverSystemDNSServers = func(context.Context) []string {
		return []string{"100.63.1.47", "127.0.0.1"}
	}
	controlPlaneDNSFallbackCandidates = []string{"127.0.0.1"}
	defer func() {
		discoverSystemDNSServers = origDiscover
		controlPlaneDNSFallbackCandidates = origFallback
	}()

	accepted := make(chan struct{})
	go func() {
		conn, _ := ln.Accept()
		if conn != nil {
			conn.Close()
		}
		close(accepted)
	}()

	conn, err := outboundControlPlaneDNSDial(
		context.Background(),
		"tcp",
		net.JoinHostPort("100.63.1.47", strconv.Itoa(port)),
	)
	if err != nil {
		t.Fatalf("outboundControlPlaneDNSDial: %v", err)
	}
	if conn != nil {
		conn.Close()
	}
	<-accepted
}

func TestFilterControlPlanePhysicalDNSServersExcludesVirtualAddresses(t *testing.T) {
	got := filterControlPlanePhysicalDNSServers([]string{
		"100.63.1.47",
		"198.18.0.2",
		"127.0.0.1",
		"169.254.1.1",
		"192.168.55.1",
		"8.8.8.8",
	})

	for _, want := range []string{"192.168.55.1", "8.8.8.8"} {
		if !stringSliceContains(got, want) {
			t.Fatalf("physical DNS servers %v missing %q", got, want)
		}
	}
	for _, forbidden := range []string{"100.63.1.47", "198.18.0.2", "127.0.0.1", "169.254.1.1"} {
		if stringSliceContains(got, forbidden) {
			t.Fatalf("physical DNS servers %v unexpectedly contain virtual/local %q", got, forbidden)
		}
	}
}

func TestControlPlaneDNSServersFallbackWhenOnlyVirtualDNSDiscovered(t *testing.T) {
	origDiscover := discoverSystemDNSServers
	origFallback := controlPlaneDNSFallbackCandidates
	discoverSystemDNSServers = func(context.Context) []string {
		return []string{"100.63.1.47", "198.18.0.2"}
	}
	controlPlaneDNSFallbackCandidates = []string{"223.5.5.5"}
	defer func() {
		discoverSystemDNSServers = origDiscover
		controlPlaneDNSFallbackCandidates = origFallback
	}()

	got := controlPlaneDNSServers(context.Background())
	if len(got) != 1 || got[0] != "223.5.5.5" {
		t.Fatalf("controlPlaneDNSServers = %v, want fallback 223.5.5.5", got)
	}
}
