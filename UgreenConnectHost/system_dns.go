package main

import (
	"context"
	"net"
	"net/netip"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode"
)

var discoverSystemDNSServers = discoverSystemDNSServersRuntime

var windowsMihomoDirectDNSCandidates = []string{
	"223.5.5.5",
	"119.29.29.29",
	"114.114.114.114",
	"180.76.76.76",
	"1.1.1.1",
	"8.8.8.8",
}

var controlPlaneDNSFallbackCandidates = []string{
	"223.5.5.5",
	"119.29.29.29",
	"114.114.114.114",
	"180.76.76.76",
}

var fullTunnelCleanDNSCandidates = []string{
	"1.1.1.1",
	"9.9.9.9",
	"8.8.8.8",
	"1.0.0.1",
	"8.8.4.4",
}

var virtualDNSAddressPrefixes = []netip.Prefix{
	netip.MustParsePrefix("100.63.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
}

type windowsDomainFakeIPDNSPlan struct {
	Enabled              bool
	HijackCIDRs          []string
	HijackRules          []string
	UpstreamServers      []string
	UpstreamExcludeCIDRs []string
}

func buildWindowsDomainFakeIPDNSPlan(enabled bool) windowsDomainFakeIPDNSPlan {
	if runtime.GOOS != "windows" || !enabled {
		return windowsDomainFakeIPDNSPlan{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	return buildDomainFakeIPDNSPlanFromSystemServers(enabled, discoverSystemDNSServers(ctx))
}

func buildWindowsBusinessDNSPlan(enabled bool, extraHijackServers []string) windowsDomainFakeIPDNSPlan {
	if runtime.GOOS != "windows" || !enabled {
		return windowsDomainFakeIPDNSPlan{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	servers := append([]string{}, discoverSystemDNSServers(ctx)...)
	servers = append(servers, extraHijackServers...)
	return buildDomainFakeIPDNSPlanFromSystemServers(enabled, servers)
}

func localVNetTUNDNSServers(tunAddr netip.Addr) []string {
	if !tunAddr.IsValid() || !tunAddr.Is4() {
		return nil
	}
	dnsAddr := tunAddr.Next()
	if !dnsAddr.IsValid() || !dnsAddr.Is4() || dnsAddr.IsUnspecified() {
		return nil
	}
	return []string{dnsAddr.String()}
}

func buildDomainFakeIPDNSPlanFromSystemServers(enabled bool, servers []string) windowsDomainFakeIPDNSPlan {
	if !enabled {
		return windowsDomainFakeIPDNSPlan{}
	}
	hijackCIDRs := systemDNSServerRouteExcludeCIDRs(servers)
	hijackRules := systemDNSServerHijackRules(servers)
	if len(hijackCIDRs) == 0 || len(hijackRules) == 0 {
		return windowsDomainFakeIPDNSPlan{}
	}
	upstreams := selectWindowsMihomoDirectDNSServers(servers)
	if len(upstreams) == 0 {
		return windowsDomainFakeIPDNSPlan{}
	}
	return windowsDomainFakeIPDNSPlan{
		Enabled:              true,
		HijackCIDRs:          hijackCIDRs,
		HijackRules:          hijackRules,
		UpstreamServers:      upstreams,
		UpstreamExcludeCIDRs: excludeRouteCIDRs(buildDNSRouteExcludeAddresses(upstreams...), hijackCIDRs),
	}
}

func buildSystemDNSRouteExcludeAddresses(configuredServers ...string) []string {
	if runtime.GOOS != "windows" || !usesSystemDNS(configuredServers...) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	return systemDNSServerRouteExcludeCIDRs(discoverSystemDNSServers(ctx))
}

func buildControlPlaneDNSRouteExcludeAddresses() []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	return systemDNSServerRouteExcludeCIDRs(controlPlaneDNSServersWithTimeout())
}

func usesSystemDNS(configuredServers ...string) bool {
	for _, server := range configuredServers {
		if strings.EqualFold(dnsServerForInfrastructure(server), "system://") {
			return true
		}
	}
	return false
}

func discoverSystemDNSServersRuntime(ctx context.Context) []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	var servers []string
	for _, args := range [][]string{
		{"interface", "ip", "show", "dnsservers"},
		{"interface", "ipv6", "show", "dnsservers"},
	} {
		out, err := exec.CommandContext(ctx, "netsh", args...).CombinedOutput()
		if err == nil || len(out) > 0 {
			servers = append(servers, parseSystemDNSServerOutput(string(out))...)
		}
	}
	if len(servers) > 0 {
		return uniqueStrings(servers)
	}
	return nil
}

func controlPlaneDNSServersWithTimeout() []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	return controlPlaneDNSServers(ctx)
}

func controlPlaneDNSServers(ctx context.Context) []string {
	servers := filterControlPlanePhysicalDNSServers(discoverSystemDNSServers(ctx))
	if len(servers) > 0 {
		return servers
	}
	return uniqueStrings(controlPlaneDNSFallbackCandidates)
}

func filterControlPlanePhysicalDNSServers(servers []string) []string {
	out := make([]string, 0, len(servers))
	for _, server := range servers {
		addr, ok := parseSystemDNSAddr(server)
		if !ok || isVirtualOrLocalDNSAddr(addr) {
			continue
		}
		out = append(out, addr.String())
	}
	return uniqueStrings(out)
}

func isVirtualOrLocalDNSAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.IsUnspecified() || addr.IsLoopback() || addr.IsMulticast() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsInterfaceLocalMulticast() {
		return true
	}
	for _, prefix := range virtualDNSAddressPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func parseSystemDNSServerOutput(output string) []string {
	tokens := strings.FieldsFunc(output, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(",;{}[]()\"'", r)
	})
	addrs := make([]string, 0, len(tokens))
	for _, token := range tokens {
		addr, ok := parseSystemDNSAddr(token)
		if !ok {
			continue
		}
		addrs = append(addrs, addr.String())
	}
	return uniqueStrings(addrs)
}

func systemDNSServerRouteExcludeCIDRs(servers []string) []string {
	out := make([]string, 0, len(servers))
	for _, server := range servers {
		addr, ok := parseSystemDNSAddr(server)
		if !ok {
			continue
		}
		if addr.Is4() {
			out = append(out, addr.String()+"/32")
		} else {
			out = append(out, addr.String()+"/128")
		}
	}
	return uniqueStrings(out)
}

func systemDNSServerHijackRules(servers []string) []string {
	out := make([]string, 0, len(servers)*2)
	for _, server := range servers {
		addr, ok := parseSystemDNSAddr(server)
		if !ok {
			continue
		}
		hostPort := net.JoinHostPort(addr.String(), "53")
		out = append(out, hostPort)
		out = append(out, "tcp://"+hostPort)
	}
	return uniqueStrings(out)
}

func excludeRouteCIDRs(cidrs []string, excluded []string) []string {
	if len(cidrs) == 0 || len(excluded) == 0 {
		return uniqueStrings(cidrs)
	}
	blocked := make(map[string]struct{}, len(excluded))
	for _, cidr := range excluded {
		cidr = strings.TrimSpace(cidr)
		if cidr == "" {
			continue
		}
		blocked[cidr] = struct{}{}
	}
	out := make([]string, 0, len(cidrs))
	for _, cidr := range cidrs {
		cidr = strings.TrimSpace(cidr)
		if cidr == "" {
			continue
		}
		if _, ok := blocked[cidr]; ok {
			continue
		}
		out = append(out, cidr)
	}
	return uniqueStrings(out)
}

func selectWindowsMihomoDirectDNSServers(hijackServers []string) []string {
	hijacked := make(map[string]struct{}, len(hijackServers))
	for _, server := range hijackServers {
		addr, ok := parseSystemDNSAddr(server)
		if !ok {
			continue
		}
		hijacked[addr.String()] = struct{}{}
	}
	out := make([]string, 0, 2)
	for _, candidate := range windowsMihomoDirectDNSCandidates {
		addr, ok := parseSystemDNSAddr(candidate)
		if !ok {
			continue
		}
		if _, blocked := hijacked[addr.String()]; blocked {
			continue
		}
		out = append(out, "udp://"+net.JoinHostPort(addr.String(), "53"))
		if len(out) >= 2 {
			break
		}
	}
	return out
}

func parseSystemDNSAddr(raw string) (netip.Addr, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return netip.Addr{}, false
	}
	if i := strings.LastIndex(value, "%"); i >= 0 {
		value = value[:i]
	}
	value = strings.Trim(value, "<>.")
	addr, err := netip.ParseAddr(value)
	if err != nil || !addr.IsValid() || addr.IsUnspecified() {
		return netip.Addr{}, false
	}
	return addr, true
}
