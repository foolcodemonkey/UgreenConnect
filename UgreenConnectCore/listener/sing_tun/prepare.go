package sing_tun

import (
	"context"
	"net/netip"
	"strings"
	"time"

	"github.com/metacubex/mihomo/component/dialer"
	"github.com/metacubex/mihomo/component/resolver"
	"github.com/metacubex/mihomo/log"

	tun "github.com/metacubex/sing-tun"
	"github.com/metacubex/sing-tun/ping"
	M "github.com/metacubex/sing/common/metadata"
	N "github.com/metacubex/sing/common/network"
)

func (h *ListenerHandler) PrepareConnection(network string, source M.Socksaddr, destination M.Socksaddr, routeContext tun.DirectRouteContext, timeout time.Duration) (tun.DirectRouteDestination, error) {
	switch network {
	case N.NetworkICMP: // our fork only send those type to PrepareConnection now
		if h.DisableICMPForwarding || h.skipPingForwardingByAddr(destination.Addr) { // skip if ICMP handling is disabled or other condition
			log.Infoln("[ICMP] %s %s --> %s using fake ping echo", network, source, destination)
			return nil, nil
		}

		icmpMode := normalizeICMPMode(h.ICMPMode)
		switch icmpMode {
		case "proxy":
			log.Infoln("[ICMP-TUN] %s %s --> %s using PROXY(strict raw-ip)", network, source, destination)
			return nil, tun.ErrDrop
		case "auto":
			// auto follows the same strict raw-ip semantics as proxy.
			log.Infoln("[ICMP-TUN] %s %s --> %s using AUTO(PROXY strict raw-ip)", network, source, destination)
			return nil, tun.ErrDrop
		default: // direct
			log.Infoln("[ICMP] %s %s --> %s using DIRECT", network, source, destination)
			directRouteDestination, err := ping.ConnectDestination(context.TODO(), log.SingLogger, dialer.ICMPControl(destination.Addr), destination.Addr, routeContext, timeout)
			if err != nil {
				log.Warnln("[ICMP] failed to connect to %s", destination)
				return nil, err
			}
			log.Debugln("[ICMP] success connect to %s", destination)
			return directRouteDestination, nil
		}
	}
	return nil, nil
}

func normalizeICMPMode(mode string) string {
	icmpMode := strings.ToLower(strings.TrimSpace(mode))
	switch icmpMode {
	case "", "proxy":
		// Default to proxy so ICMP enters tunnel data plane instead of
		// leaking to system-direct route.
		return "proxy"
	case "auto", "direct":
		return icmpMode
	case "glx":
		// Alias: glx uses the same tunnel routing path in core.
		return "proxy"
	default:
		log.Warnln("[ICMP] unsupported mode %q, fallback to proxy", mode)
		return "proxy"
	}
}

func (h *ListenerHandler) skipPingForwardingByAddr(addr netip.Addr) bool {
	for _, prefix := range h.Inet4Address { // skip in interface ipv4 range
		if prefix.Contains(addr) {
			return true
		}
	}
	for _, prefix := range h.Inet6Address { // skip in interface ipv6 range
		if prefix.Contains(addr) {
			return true
		}
	}
	if resolver.IsFakeIP(addr) { // skip in fakeIp pool
		return true
	}
	return false
}
