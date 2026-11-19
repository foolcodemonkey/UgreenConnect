package main

import (
	"context"
	"errors"
	"net/netip"
	"reflect"
	"testing"
)

func TestCoreConfigRequiresBusinessFakeIPRoute(t *testing.T) {
	fakeConfig := []byte(`
tun:
  route-address:
    - 198.18.0.0/16
dns:
  enhanced-mode: fake-ip
`)
	if !coreConfigRequiresBusinessFakeIPRoute(fakeConfig) {
		t.Fatal("fake-ip config with route-address should require Windows fake-ip route")
	}

	fullTunnelConfig := []byte(`
tun:
  auto-route: true
dns:
  enhanced-mode: redir-host
`)
	if coreConfigRequiresBusinessFakeIPRoute(fullTunnelConfig) {
		t.Fatal("full tunnel redir-host config should not require business fake-ip route")
	}

	dnsOnlyConfig := []byte(`
dns:
  enhanced-mode: fake-ip
`)
	if !coreConfigRequiresBusinessFakeIPRoute(dnsOnlyConfig) {
		t.Fatal("all-TUN fake-ip DNS should require an explicit Windows fake-ip route")
	}
}

func TestWindowsFakeIPRouteExistsParsesRoutePrint(t *testing.T) {
	old := fakeIPRouteCommand
	defer func() { fakeIPRouteCommand = old }()

	fakeIPRouteCommand = func(context.Context, string, ...string) (string, error) {
		return `
IPv4 Route Table
===========================================================================
Active Routes:
Network Destination        Netmask          Gateway       Interface  Metric
        198.18.0.0      255.255.0.0      100.63.1.46     100.63.1.46      1
`, nil
	}
	if !windowsFakeIPRouteExists(context.Background()) {
		t.Fatal("expected fake-ip route to be detected")
	}

	fakeIPRouteCommand = func(context.Context, string, ...string) (string, error) {
		return `
IPv4 Route Table
===========================================================================
Active Routes:
  None
`, nil
	}
	if windowsFakeIPRouteExists(context.Background()) {
		t.Fatal("expected fake-ip route to be absent")
	}
}

func TestEnsureWindowsFakeIPRouteAddsRouteWhenAbsent(t *testing.T) {
	oldCommand := fakeIPRouteCommand
	defer func() { fakeIPRouteCommand = oldCommand }()

	var calls [][]string
	prints := 0
	fakeIPRouteCommand = func(_ context.Context, name string, args ...string) (string, error) {
		call := append([]string{name}, args...)
		calls = append(calls, call)
		if len(args) > 0 && args[0] == "print" {
			prints++
			if prints == 1 {
				return "Active Routes:\n  None\n", nil
			}
			return "198.18.0.0 255.255.0.0 100.63.1.46 100.63.1.46 1", nil
		}
		return "OK", nil
	}

	oldFind := findInterfaceForAddrFunc
	findInterfaceForAddrFunc = func(addr netip.Addr) (fakeIPRouteInterface, bool) {
		return fakeIPRouteInterface{Index: 36}, true
	}
	defer func() { findInterfaceForAddrFunc = oldFind }()

	if err := ensureWindowsFakeIPRoute(netip.MustParseAddr("100.63.1.46")); err != nil {
		t.Fatalf("ensureWindowsFakeIPRoute returned error: %v", err)
	}
	wantAdd := []string{"route", "add", "198.18.0.0", "mask", "255.255.0.0", "100.63.1.46", "if", "36", "metric", "1"}
	found := false
	for _, call := range calls {
		if reflect.DeepEqual(call, wantAdd) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("route add call not found in %v", calls)
	}
}

func TestEnsureWindowsFakeIPRouteFailsWhenAddDoesNotInstallRoute(t *testing.T) {
	oldCommand := fakeIPRouteCommand
	defer func() { fakeIPRouteCommand = oldCommand }()

	fakeIPRouteCommand = func(_ context.Context, _ string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "add" {
			return "OK", nil
		}
		return "Active Routes:\n  None\n", nil
	}
	oldFind := findInterfaceForAddrFunc
	findInterfaceForAddrFunc = func(addr netip.Addr) (fakeIPRouteInterface, bool) {
		return fakeIPRouteInterface{Index: 36}, true
	}
	defer func() { findInterfaceForAddrFunc = oldFind }()

	if err := ensureWindowsFakeIPRoute(netip.MustParseAddr("100.63.1.46")); err == nil {
		t.Fatal("expected error when route add does not produce route table entry")
	}

	fakeIPRouteCommand = func(_ context.Context, _ string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "add" {
			return "denied", errors.New("access denied")
		}
		return "Active Routes:\n  None\n", nil
	}
	if err := ensureWindowsFakeIPRoute(netip.MustParseAddr("100.63.1.46")); err == nil {
		t.Fatal("expected route add failure")
	}
}
