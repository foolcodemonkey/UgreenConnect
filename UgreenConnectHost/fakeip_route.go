package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"strings"
	"time"
)

const (
	windowsFakeIPRouteNetwork = "198.18.0.0"
	windowsFakeIPRouteMask    = "255.255.0.0"
)

type fakeIPRouteCommandFunc func(ctx context.Context, name string, args ...string) (string, error)

var fakeIPRouteCommand fakeIPRouteCommandFunc = runFakeIPRouteCommand

type fakeIPRouteInterface struct {
	Index int
}

var findInterfaceForAddrFunc = findInterfaceForAddr

func coreConfigRequiresBusinessFakeIPRoute(generated []byte) bool {
	content := string(generated)
	return strings.Contains(content, "enhanced-mode: fake-ip")
}

func (s *supervisor) reconcileWindowsFakeIPRouteForConfig(generated []byte) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	if !coreConfigRequiresBusinessFakeIPRoute(generated) {
		cleanupWindowsFakeIPRoute()
		return nil
	}
	_, tunAddr, ok := s.localVNetTUNAddress()
	if !ok || !tunAddr.Is4() {
		return fmt.Errorf("fake-ip route requires local Meta TUN IPv4 address")
	}
	return ensureWindowsFakeIPRoute(tunAddr)
}

func ensureWindowsFakeIPRoute(tunAddr netip.Addr) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if windowsFakeIPRouteExists(ctx) {
		hostInfof("fake-ip route verified: %s -> Meta/TUN", accelerationFakeIPRouteCIDR)
		return nil
	}
	iface, ok := findInterfaceForAddrFunc(tunAddr)
	if !ok {
		return fmt.Errorf("fake-ip route interface not found for TUN address %s", tunAddr)
	}
	args := []string{
		"add",
		windowsFakeIPRouteNetwork,
		"mask",
		windowsFakeIPRouteMask,
		tunAddr.String(),
		"if",
		fmt.Sprintf("%d", iface.Index),
		"metric",
		"1",
	}
	if out, err := fakeIPRouteCommand(ctx, "route", args...); err != nil {
		return fmt.Errorf("add fake-ip route %s via %s if=%d: %w: %s", accelerationFakeIPRouteCIDR, tunAddr, iface.Index, err, strings.TrimSpace(out))
	}
	if !windowsFakeIPRouteExists(ctx) {
		return fmt.Errorf("fake-ip route add completed but %s is still absent from Windows route table", accelerationFakeIPRouteCIDR)
	}
	hostInfof("fake-ip route repaired: %s via %s if=%d", accelerationFakeIPRouteCIDR, tunAddr, iface.Index)
	return nil
}

func cleanupWindowsFakeIPRoute() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if !windowsFakeIPRouteExists(ctx) {
		return
	}
	out, err := fakeIPRouteCommand(ctx, "route", "delete", windowsFakeIPRouteNetwork, "mask", windowsFakeIPRouteMask)
	if err != nil {
		hostWarnf("fake-ip route cleanup failed: %s err=%v output=%s", accelerationFakeIPRouteCIDR, err, strings.TrimSpace(out))
		return
	}
	hostInfof("fake-ip route cleaned: %s", accelerationFakeIPRouteCIDR)
}

func windowsFakeIPRouteExists(ctx context.Context) bool {
	out, err := fakeIPRouteCommand(ctx, "route", "print", windowsFakeIPRouteNetwork)
	if err != nil && strings.TrimSpace(out) == "" {
		return false
	}
	text := strings.ToLower(out)
	return strings.Contains(text, strings.ToLower(windowsFakeIPRouteNetwork)) &&
		!strings.Contains(text, "active routes:\r\n  none") &&
		!strings.Contains(text, "active routes:\n  none")
}

func findInterfaceForAddr(addr netip.Addr) (fakeIPRouteInterface, bool) {
	if !addr.IsValid() {
		return fakeIPRouteInterface{}, false
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return fakeIPRouteInterface{}, false
	}
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, one := range addrs {
			ip, _, err := net.ParseCIDR(one.String())
			if err != nil {
				ip = net.ParseIP(one.String())
			}
			if ip == nil {
				continue
			}
			parsed, err := netip.ParseAddr(ip.String())
			if err == nil && parsed == addr {
				return fakeIPRouteInterface{Index: iface.Index}, true
			}
		}
	}
	return fakeIPRouteInterface{}, false
}

func runFakeIPRouteCommand(ctx context.Context, name string, args ...string) (string, error) {
	out, err := execCommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}
