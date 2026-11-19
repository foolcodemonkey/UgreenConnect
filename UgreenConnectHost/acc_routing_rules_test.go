package main

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestAppendAccelerationTailRulesByModeAndDirection(t *testing.T) {
	tests := []struct {
		name string
		ctx  accRoutingContext
		want []string
	}{
		{
			name: "full tunnel",
			ctx:  accRoutingContext{Mode: accModeFullTunnel, DefaultExit: defaultProxyGroupName},
			want: []string{"  - MATCH,PROXY_DEFAULT\n"},
		},
		{
			name: "targeted",
			ctx:  accRoutingContext{Mode: accModeTargeted, DefaultExit: defaultProxyGroupName},
			want: []string{"  - MATCH,DIRECT\n"},
		},
		{
			name: "full outbound geoip ready",
			ctx:  accRoutingContext{Mode: accModeFull, Direction: accDirectionOutbound, GeoIPReady: true, DefaultExit: defaultProxyGroupName},
			want: []string{"  - GEOIP,CN,DIRECT\n", "  - MATCH,PROXY_DEFAULT\n"},
		},
		{
			name: "full inbound geoip ready",
			ctx:  accRoutingContext{Mode: accModeFull, Direction: accDirectionInbound, GeoIPReady: true, DefaultExit: defaultProxyGroupName},
			want: []string{"  - GEOIP,CN,PROXY_DEFAULT\n", "  - MATCH,DIRECT\n"},
		},
		{
			name: "full geoip unavailable",
			ctx:  accRoutingContext{Mode: accModeFull, Direction: accDirectionOutbound, GeoIPReady: false, DefaultExit: defaultProxyGroupName},
			want: []string{"  - MATCH,PROXY_DEFAULT\n"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var sb strings.Builder
			appendAccelerationTailRules(&sb, tt.ctx)
			got := sb.String()
			for _, want := range tt.want {
				if !strings.Contains(got, want) {
					t.Fatalf("tail rules missing %q in:\n%s", want, got)
				}
			}
		})
	}
}

func TestAccelerationDNSUsesFakeIPButForcesWhiteDomainsToRealIP(t *testing.T) {
	ctx := accRoutingContext{
		Mode: accModeTargeted,
	}
	var sb strings.Builder
	appendAccelerationDNSOptions(&sb, ctx, runtimePolicyRules{ProxyDomains: []string{"www.google.com"}}, nil)
	got := sb.String()
	for _, want := range []string{
		"  enhanced-mode: fake-ip\n",
		"  fake-ip-range: 198.18.0.1/16\n",
		"    - DOMAIN,www.google.com,real-ip\n",
		"    - MATCH,fake-ip\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("DNS options missing %q in:\n%s", want, got)
		}
	}
}

func TestAccModeNumericProtocolMapping(t *testing.T) {
	if normalizeAccMode(1) != accModeFull {
		t.Fatalf("mode=1 should map to full acceleration")
	}
	if normalizeAccMode(2) != accModeTargeted {
		t.Fatalf("mode=2 should map to targeted acceleration")
	}
}

func TestIdleCoreConfigDisablesMixedPort(t *testing.T) {
	got := renderIdleCoreConfigYAML()
	if !strings.Contains(got, "mixed-port: 0\n") {
		t.Fatalf("idle config should disable mixed-port to avoid GLX DialContext entry:\n%s", got)
	}
	if strings.Contains(got, "mixed-port: 7890") {
		t.Fatalf("idle config exposes legacy mixed-port 7890:\n%s", got)
	}
}

func TestAccelerationGeoIPReadyUsesInstallConfigGeoIP(t *testing.T) {
	dir := t.TempDir()
	runtimeDir := filepath.Join(dir, "app", "runtime")
	s := &supervisor{cfg: config{homeDir: dir, runtimeDir: runtimeDir}}
	writeHealthyGeoIPMetaDB(t, filepath.Join(dir, "config", "geoip.metadb"))

	if _, err := os.Stat(filepath.Join(dir, "geoip.metadb")); !os.IsNotExist(err) {
		t.Fatalf("legacy home geoip.metadb should be absent, err=%v", err)
	}
	if !s.accelerationGeoIPReady() {
		t.Fatal("geoip should be ready from homeDir/config/geoip.metadb")
	}

	got := s.accelerationGeoIPMetaDBPaths()
	wantFirst := filepath.Join(dir, "config", "geoip.metadb")
	if len(got) == 0 || got[0] != wantFirst {
		t.Fatalf("first geoip candidate = %v, want %q", got, wantFirst)
	}
}

func TestAppendWindowsTUNDNSHijackDoesNotUseBroadAny53(t *testing.T) {
	var sb strings.Builder
	appendWindowsTUNDNSHijack(&sb, windowsDomainFakeIPDNSPlan{})
	got := sb.String()

	if strings.Contains(got, "any:53") || strings.Contains(got, "dns-hijack") {
		t.Fatalf("Windows TUN DNS hijack must stay disabled by default:\n%s", got)
	}
}

func TestAppendWindowsTUNDNSHijackUsesSpecificSystemDNSOnly(t *testing.T) {
	plan := buildDomainFakeIPDNSPlanFromSystemServers(true, []string{"114.114.114.114", "180.76.76.76"})
	if !plan.Enabled {
		t.Fatal("plan disabled, want enabled for discovered system DNS")
	}

	var sb strings.Builder
	appendWindowsTUNDNSHijack(&sb, plan)
	got := sb.String()

	for _, want := range []string{
		"  dns-hijack:\n",
		"    - 114.114.114.114:53\n",
		"    - tcp://114.114.114.114:53\n",
		"    - 180.76.76.76:53\n",
		"    - tcp://180.76.76.76:53\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("dns-hijack missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "any:53") {
		t.Fatalf("dns-hijack must not use broad any:53:\n%s", got)
	}
}

func TestAppendWindowsTUNDNSHijackQuotesIPv6UDPAddress(t *testing.T) {
	plan := buildDomainFakeIPDNSPlanFromSystemServers(true, []string{"fec0:0:0:ffff::1"})
	if !plan.Enabled {
		t.Fatal("plan disabled, want enabled for discovered IPv6 system DNS")
	}

	var sb strings.Builder
	appendWindowsTUNDNSHijack(&sb, plan)
	got := sb.String()

	if strings.Contains(got, "    - [fec0:0:0:ffff::1]:53\n") {
		t.Fatalf("bare IPv6 host:port is parsed as invalid YAML for mihomo dns-hijack:\n%s", got)
	}
	if !strings.Contains(got, "    - \"[fec0:0:0:ffff::1]:53\"\n") {
		t.Fatalf("dns-hijack missing quoted IPv6 UDP address in:\n%s", got)
	}
	if !strings.Contains(got, "    - tcp://[fec0:0:0:ffff::1]:53\n") {
		t.Fatalf("dns-hijack missing IPv6 TCP address in:\n%s", got)
	}
}

func TestBuildAccelerationRouteAddressesTargetedScopesToProxyCIDRs(t *testing.T) {
	dir := t.TempDir()
	confDir := filepath.Join(dir, "conf.d")
	if err := os.MkdirAll(confDir, 0o755); err != nil {
		t.Fatalf("mkdir conf.d: %v", err)
	}
	if err := os.WriteFile(filepath.Join(confDir, "hk-ips.txt"), []byte("203.0.113.0/24\n203.0.113.10\n"), 0o644); err != nil {
		t.Fatalf("write acc ip file: %v", err)
	}

	s := &supervisor{cfg: config{runtimeDir: dir, homeDir: dir}}
	s.routeResolver = &routeResolver{s: s}
	ctx := accRoutingContext{
		Mode:        accModeTargeted,
		DefaultExit: defaultProxyGroupName,
		Groups: []accRoutingGroup{{
			Group:     edgeAccGroup{Code: "HK", WhiteIP: "hk-ips.txt"},
			ProxyName: "PROXY_HK",
		}},
	}
	runtimeRules := runtimePolicyRules{
		DirectCIDRs:   []string{"198.51.100.0/24"},
		ProxyCIDRs:    []string{"8.8.8.8/32", "8.8.4.0/24"},
		ProxyDomains:  []string{"video.example.com"},
		ProxyPorts:    []string{"443"},
		DirectDomains: []string{"ads.example.com"},
	}

	got, shouldEmit := buildAccelerationRouteAddresses(ctx, runtimeRules, s.resolveACCDataFile)
	if !shouldEmit {
		t.Fatalf("shouldEmit = false routeAddresses=%v, want scoped TUN for targeted real-ip rules", got)
	}
	for _, want := range []string{"203.0.113.0/24", "203.0.113.10/32", "8.8.8.8/32", "8.8.4.0/24"} {
		if !stringSliceContains(got, want) {
			t.Fatalf("route addresses = %v missing %q", got, want)
		}
	}

	excludes := buildAccelerationRouteExcludeAddresses(ctx, runtimeRules, s.resolveACCDataFile)
	if !stringSliceContains(excludes, "198.51.100.0/24") {
		t.Fatalf("route excludes %v missing direct CIDR", excludes)
	}
}

func TestBuildAccelerationRouteAddressesTargetedUsesResolvedWhiteDomainCIDRs(t *testing.T) {
	ctx := accRoutingContext{
		Mode:                    accModeTargeted,
		DefaultExit:             defaultProxyGroupName,
		DynamicWhiteDomainCIDRs: []string{"142.251.42.228/32"},
	}
	runtimeRules := runtimePolicyRules{
		ProxyDomains: []string{"video.example.com"},
		ProxyCIDRs:   []string{"8.8.8.8/32"},
		DirectCIDRs:  []string{"198.51.100.0/24"},
	}

	got, shouldEmit := buildAccelerationRouteAddresses(ctx, runtimeRules, nil)
	if !shouldEmit {
		t.Fatalf("shouldEmit = false routeAddresses=%v, want scoped TUN for targeted domain white lists", got)
	}
	for _, want := range []string{"8.8.8.8/32", "142.251.42.228/32"} {
		if !stringSliceContains(got, want) {
			t.Fatalf("route addresses = %v missing %q", got, want)
		}
	}
	if stringSliceContains(got, accelerationFakeIPRouteCIDR) {
		t.Fatalf("route addresses = %v should not contain fake-ip route CIDR", got)
	}
}

func TestFullTunnelDoesNotEnableBusinessFakeIP(t *testing.T) {
	ctx := accRoutingContext{Mode: accModeFullTunnel, DefaultExit: defaultProxyGroupName}
	runtimeRules := runtimePolicyRules{
		ProxyDomains: []string{"www.google.com"},
		ProxyCIDRs:   []string{"1.1.1.1/32"},
	}

	if hasAccelerationFakeIPDomains(ctx, runtimeRules, nil) {
		t.Fatal("full tunnel must not enable business fake-ip domains")
	}
	got, shouldEmit := buildAccelerationRouteAddresses(ctx, runtimeRules, nil)
	if shouldEmit || len(got) != 0 {
		t.Fatalf("full tunnel route addresses = %v shouldEmit=%t, want no scoped business fake-ip routes", got, shouldEmit)
	}
	var sb strings.Builder
	appendAccelerationDNSOptions(&sb, ctx, runtimeRules, nil)
	dnsOptions := sb.String()
	if strings.Contains(dnsOptions, "fake-ip") {
		t.Fatalf("full tunnel DNS options should not contain business fake-ip:\n%s", dnsOptions)
	}
	if !strings.Contains(dnsOptions, "  enhanced-mode: redir-host\n") {
		t.Fatalf("full tunnel DNS options should stay redir-host:\n%s", dnsOptions)
	}
}

func TestBuildAccelerationRouteAddressesTargetedDoesNotUseFakeIPForBlackDomainsOnly(t *testing.T) {
	ctx := accRoutingContext{Mode: accModeTargeted, DefaultExit: defaultProxyGroupName}
	runtimeRules := runtimePolicyRules{DirectDomains: []string{"ads.example.com"}}

	got, shouldEmit := buildAccelerationRouteAddresses(ctx, runtimeRules, nil)
	if !shouldEmit {
		t.Fatalf("shouldEmit = false routeAddresses=%v, want scoped TUN for targeted mode", got)
	}
	if len(got) != 0 {
		t.Fatalf("route addresses = %v, want empty when only direct domain rules exist", got)
	}
}

func TestWhiteDNSAloneDoesNotCreateBusinessRoutes(t *testing.T) {
	dir := t.TempDir()
	confDir := filepath.Join(dir, "conf.d")
	if err := os.MkdirAll(confDir, 0o755); err != nil {
		t.Fatalf("mkdir conf.d: %v", err)
	}
	if err := os.WriteFile(filepath.Join(confDir, "dns.txt"), []byte("8.8.8.8\n1.1.1.1\n"), 0o644); err != nil {
		t.Fatalf("write acc dns file: %v", err)
	}

	s := &supervisor{cfg: config{runtimeDir: dir, homeDir: dir}}
	s.routeResolver = &routeResolver{s: s}
	ctx := accRoutingContext{
		Mode:        accModeTargeted,
		DefaultExit: defaultProxyGroupName,
		Groups: []accRoutingGroup{{
			Group:     edgeAccGroup{Code: "HK", WhiteDNS: "dns.txt"},
			ProxyName: "PROXY_HK",
		}},
	}
	runtimeRules, ok := decodeBlackWhiteRuntimePolicyRules(map[string]any{
		"whiteDns": []any{"8.8.4.4"},
	})
	if ok && !runtimeRules.empty() {
		t.Fatalf("whiteDns should not decode as business policy rules: %+v", runtimeRules)
	}

	got, shouldEmit := buildAccelerationRouteAddresses(ctx, runtimeRules, s.resolveACCDataFile)
	if !shouldEmit {
		t.Fatalf("shouldEmit = false routeAddresses=%v, want scoped TUN for targeted mode", got)
	}
	if len(got) != 0 {
		t.Fatalf("route addresses = %v, want empty when only whiteDns exists", got)
	}

	var sb strings.Builder
	appendAccelerationDNSOptions(&sb, ctx, runtimeRules, s.resolveACCDataFile)
	dnsOptions := sb.String()
	for _, want := range []string{"  enhanced-mode: fake-ip\n", "    - MATCH,fake-ip\n"} {
		if !strings.Contains(dnsOptions, want) {
			t.Fatalf("DNS options missing %q for targeted all-TUN mode:\n%s", want, dnsOptions)
		}
	}
}

func TestBuildACCWhiteDomainIPRulesResolvesExactAndSuffixDomainsWithWhiteDNS(t *testing.T) {
	dir := t.TempDir()
	confDir := filepath.Join(dir, "conf.d")
	if err := os.MkdirAll(confDir, 0o755); err != nil {
		t.Fatalf("mkdir conf.d: %v", err)
	}
	if err := os.WriteFile(filepath.Join(confDir, "domains.txt"), []byte("www.google.com\n*.google.com\nblocked.example.com\n"), 0o644); err != nil {
		t.Fatalf("write domain file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(confDir, "dns.txt"), []byte("8.8.8.8\n"), 0o644); err != nil {
		t.Fatalf("write dns file: %v", err)
	}

	s := &supervisor{cfg: config{runtimeDir: dir, homeDir: dir}}
	s.routeResolver = &routeResolver{s: s}
	ctx := accRoutingContext{
		Mode:        accModeTargeted,
		DefaultExit: defaultProxyGroupName,
		Groups: []accRoutingGroup{{
			Group:     edgeAccGroup{Code: "US", WhiteDomain: "domains.txt", WhiteDNS: "dns.txt"},
			ProxyName: "PROXY_US",
		}},
	}
	runtimeRules := runtimePolicyRules{
		DirectDomains: []string{"blocked.example.com"},
	}
	seenDomains := map[string]struct{}{}
	resolver := func(ctx context.Context, candidate accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
		if len(candidate.Servers) != 1 || candidate.Servers[0] != "8.8.8.8" {
			t.Fatalf("resolver servers = %v, want normalized whiteDns", candidate.Servers)
		}
		seenDomains[candidate.Domain] = struct{}{}
		var ip netip.Addr
		switch candidate.Domain {
		case "www.google.com":
			ip = netip.MustParseAddr("142.251.42.228")
		case "google.com":
			ip = netip.MustParseAddr("142.250.72.14")
		default:
			t.Fatalf("resolver called for %q, want exact and suffix-derived google domains only", candidate.Domain)
		}
		return accWhiteDomainResolveResult{Answers: []accWhiteDomainDNSAnswer{{IP: ip, QType: "A", TTL: 300}}}, nil
	}

	rules := buildACCWhiteDomainIPRules(context.Background(), ctx, runtimeRules, s.resolveACCDataFile, resolver)
	if _, ok := seenDomains["www.google.com"]; !ok {
		t.Fatalf("resolver domains = %v, want suffix-derived www.google.com", seenDomains)
	}
	if _, ok := seenDomains["google.com"]; !ok {
		t.Fatalf("resolver domains = %v, want suffix apex google.com", seenDomains)
	}
	if len(rules) != 2 {
		t.Fatalf("rules = %+v, want exact and suffix-derived IP-CIDR rules", rules)
	}
	gotRules := map[string]accResolvedWhiteDomainRule{}
	for _, rule := range rules {
		gotRules[rule.Domain] = rule
	}
	if rule := gotRules["www.google.com"]; rule.CIDR != "142.251.42.228/32" || rule.Proxy != "PROXY_US" {
		t.Fatalf("www.google.com rule = %+v, want real-IP rule through PROXY_US", rule)
	}
	if rule := gotRules["google.com"]; rule.CIDR != "142.250.72.14/32" || rule.Proxy != "PROXY_US" {
		t.Fatalf("google.com rule = %+v, want suffix apex real-IP rule through PROXY_US", rule)
	}
}

func TestBuildACCWhiteDomainCandidatesCarriesGroupExitTarget(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "domains.txt"), []byte("www.google.com\n"), 0o644); err != nil {
		t.Fatalf("write domains: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dns.txt"), []byte("47.251.184.18\n"), 0o644); err != nil {
		t.Fatalf("write DNS: %v", err)
	}
	ctx := accRoutingContext{
		Mode: accModeTargeted,
		Groups: []accRoutingGroup{{
			Group:     edgeAccGroup{Code: "US", WhiteDomain: "domains.txt", WhiteDNS: "dns.txt"},
			ProxyName: "PROXY_US", IsDefault: true,
		}},
		ExitTargets: []accExitTarget{{Code: "US", ProxyName: "PROXY_US", SN: "sn-us", Generation: 42, IsDefault: true}},
	}
	candidates := buildACCWhiteDomainCandidates(ctx, runtimePolicyRules{}, func(name string) string { return filepath.Join(dir, name) })
	if len(candidates) != 1 {
		t.Fatalf("candidates = %+v", candidates)
	}
	got := candidates[0]
	if got.ExitCode != "US" || got.ExitSN != "sn-us" || got.Generation != 42 {
		t.Fatalf("candidate exit target = %+v", got)
	}
}

func TestResolveACCWhiteDomainCandidatesContinuesAfterOneDomainFails(t *testing.T) {
	candidates := []accWhiteDomainCandidate{
		{Domain: "www.gov.hk", Proxy: "PROXY_HK", Servers: []string{"8.218.222.173"}},
		{Domain: "www.google.com", Proxy: "PROXY_US", Servers: []string{"47.251.184.18"}},
	}
	resolver := func(ctx context.Context, candidate accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
		if candidate.Domain == "www.gov.hk" {
			return accWhiteDomainResolveResult{}, context.DeadlineExceeded
		}
		if candidate.Domain != "www.google.com" {
			t.Fatalf("unexpected domain %q", candidate.Domain)
		}
		return accWhiteDomainResolveResult{Answers: []accWhiteDomainDNSAnswer{
			{IP: netip.MustParseAddr("10.0.0.1"), QType: "A", TTL: 300},
			{IP: netip.MustParseAddr("198.18.0.1"), QType: "A", TTL: 300},
			{IP: netip.MustParseAddr("142.251.151.119"), QType: "A", TTL: 300},
		}}, nil
	}

	rules := resolveACCWhiteDomainCandidates(context.Background(), candidates, resolver)
	if len(rules) != 1 {
		t.Fatalf("rules = %+v, want only clean google rule after first domain fails", rules)
	}
	if rules[0].Domain != "www.google.com" || rules[0].CIDR != "142.251.151.119/32" || rules[0].Proxy != "PROXY_US" {
		t.Fatalf("rule = %+v, want clean google real-IP rule through PROXY_US", rules[0])
	}
}

func TestResolveACCWhiteDomainCandidatesKeepsDomainsSharingOneIP(t *testing.T) {
	candidates := []accWhiteDomainCandidate{
		{Domain: "one.example.com", Proxy: "PROXY_US", Servers: []string{"47.251.184.18"}},
		{Domain: "two.example.com", Proxy: "PROXY_US", Servers: []string{"47.251.184.18"}},
	}
	resolver := func(context.Context, accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
		return accWhiteDomainResolveResult{Answers: []accWhiteDomainDNSAnswer{{IP: netip.MustParseAddr("142.251.151.119"), QType: "A", TTL: 300}}}, nil
	}

	rules := resolveACCWhiteDomainCandidates(context.Background(), candidates, resolver)
	if len(rules) != 2 {
		t.Fatalf("rules = %+v, want one hosts mapping per domain", rules)
	}
	var policy strings.Builder
	appendACCResolvedWhiteDomainPolicyRules(&policy, rules)
	if got := strings.Count(policy.String(), "IP-CIDR,142.251.151.119/32,PROXY_US"); got != 1 {
		t.Fatalf("IP-CIDR rule count = %d, want one; rules:\n%s", got, policy.String())
	}
	var hosts strings.Builder
	appendACCResolvedWhiteDomainHosts(&hosts, rules)
	for _, domain := range []string{"one.example.com", "two.example.com"} {
		if !strings.Contains(hosts.String(), "  "+domain+":") {
			t.Fatalf("hosts mapping missing %s:\n%s", domain, hosts.String())
		}
	}
}

func TestProtectedACCWhiteDomainIPResolverUsesCoreResult(t *testing.T) {
	coreCalled := false
	resolver := protectedACCWhiteDomainIPResolver(
		func(ctx context.Context, candidate accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
			coreCalled = true
			if candidate.Domain != "www.google.com" {
				t.Fatalf("core resolver domain = %q", candidate.Domain)
			}
			return accWhiteDomainResolveResult{Answers: []accWhiteDomainDNSAnswer{{IP: netip.MustParseAddr("142.251.151.119"), QType: "A", TTL: 300}}}, nil
		},
	)

	result, err := resolver(context.Background(), accWhiteDomainCandidate{Domain: "www.google.com", Servers: []string{"47.251.184.18"}})
	if err != nil {
		t.Fatalf("resolver error: %v", err)
	}
	if !coreCalled {
		t.Fatal("core resolver was not called")
	}
	if len(result.Answers) != 1 || result.Answers[0].IP != netip.MustParseAddr("142.251.151.119") {
		t.Fatalf("answers = %v, want core result", result.Answers)
	}
}

func TestProtectedACCWhiteDomainIPResolverRejectsCoreFailureWithoutDirectFallback(t *testing.T) {
	resolver := protectedACCWhiteDomainIPResolver(
		func(ctx context.Context, candidate accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
			return accWhiteDomainResolveResult{}, fmt.Errorf("core unavailable")
		},
	)

	result, err := resolver(context.Background(), accWhiteDomainCandidate{Domain: "www.google.com", Servers: []string{"47.251.184.18"}})
	if err == nil || !strings.Contains(err.Error(), "direct UDP fallback is disabled") {
		t.Fatalf("resolver error = %v, want protected-path failure", err)
	}
	if len(result.Answers) != 0 {
		t.Fatalf("answers = %v, want no direct fallback result", result.Answers)
	}
}

func TestFlowL3SkipsHostWhiteDomainIPPool(t *testing.T) {
	dir := t.TempDir()
	s := &supervisor{
		cfg: config{
			runtimeDir:         dir,
			glxDataPayloadMode: "flow_over_l3",
		},
	}

	got := s.withACCWhiteDomainIPRules(accRoutingContext{}, runtimePolicyRules{})
	if len(got.DynamicWhiteDomainRules) != 0 || len(got.DynamicWhiteDomainCIDRs) != 0 {
		t.Fatalf("FlowL3 rendered Host white-domain ownership: rules=%v cidrs=%v", got.DynamicWhiteDomainRules, got.DynamicWhiteDomainCIDRs)
	}
	if s.whiteDomainRefreshCoordinator != nil {
		t.Fatal("FlowL3 created the legacy Host white-domain refresh coordinator")
	}
	if _, err := os.Stat(filepath.Join(dir, "acc-white-domain-ip-pool.json")); !os.IsNotExist(err) {
		t.Fatalf("FlowL3 persisted the legacy white-domain pool: %v", err)
	}
}

func TestFlowL3RetiresLegacyWhiteDomainPoolSnapshot(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, accWhiteDomainPoolSnapshotFile)
	if err := os.WriteFile(path, []byte(`{"status":"ready"}`), 0o644); err != nil {
		t.Fatalf("write legacy pool snapshot: %v", err)
	}
	s := &supervisor{
		cfg: config{runtimeDir: dir, glxDataPayloadMode: "flow_over_l3"},
	}
	if err := s.retireFlowL3WhiteDomainIPPool(); err != nil {
		t.Fatalf("retire legacy pool snapshot: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("legacy pool snapshot still exists: %v", err)
	}
}

func TestWhiteDomainResolverRejectsControlPlaneBypassAnswers(t *testing.T) {
	resolver := blockControlPlaneWhiteDomainAnswers(
		func(context.Context, accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
			return accWhiteDomainResolveResult{Answers: []accWhiteDomainDNSAnswer{
				{IP: netip.MustParseAddr("203.0.113.8"), QType: "A", TTL: 300},
				{IP: netip.MustParseAddr("142.251.151.119"), QType: "A", TTL: 300},
			}}, nil
		},
		controlPlaneBypassTargets{CIDRs: []string{"203.0.113.8/32"}},
	)
	result, err := resolver(context.Background(), accWhiteDomainCandidate{Domain: "www.google.com"})
	if err != nil {
		t.Fatalf("resolver: %v", err)
	}
	if len(result.Answers) != 1 || result.Answers[0].IP.String() != "142.251.151.119" {
		t.Fatalf("control-plane answer was not filtered: %+v", result.Answers)
	}
}

func TestAppendACCResolvedWhiteDomainHostsOverridesCoreDNS(t *testing.T) {
	rules := []accResolvedWhiteDomainRule{
		{Domain: "www.google.com", CIDR: "142.251.151.119/32", Proxy: "PROXY_US"},
		{Domain: "www.google.com", CIDR: "142.251.152.119/32", Proxy: "PROXY_DEFAULT"},
		{Domain: "www.baidu.com", CIDR: "103.235.46.102/32", Proxy: "PROXY_US"},
	}

	var sb strings.Builder
	appendACCResolvedWhiteDomainHosts(&sb, rules)
	got := sb.String()

	assertRuleOrder(t, got,
		"hosts:",
		"  www.baidu.com:",
		"    - 103.235.46.102",
		"  www.google.com:",
		"    - 142.251.151.119",
		"    - 142.251.152.119",
	)
}

func TestBuildAccelerationRouteAddressesFullInboundUsesAutoRouteWithoutCIDRExpansion(t *testing.T) {
	ctx := accRoutingContext{
		Mode:                    accModeFull,
		Direction:               accDirectionInbound,
		GeoIPReady:              true,
		DefaultExit:             defaultProxyGroupName,
		CNCIDRs:                 []string{"10.0.0.0/24"},
		DynamicWhiteDomainCIDRs: []string{"142.251.42.228/32"},
	}
	runtimeRules := runtimePolicyRules{
		ProxyCIDRs:   []string{"8.8.8.8/32"},
		ProxyDomains: []string{"video.example.com"},
		DirectCIDRs:  []string{"198.51.100.5/32"},
	}

	got, shouldEmit := buildAccelerationRouteAddresses(ctx, runtimeRules, nil)
	if shouldEmit || len(got) != 0 {
		t.Fatalf("routeAddresses = %v shouldEmit=%t, want full auto-route without CN CIDR expansion", got, shouldEmit)
	}
}

func TestBuildAccelerationRouteAddressesFullOutboundUsesAutoRouteWithoutCIDRExpansion(t *testing.T) {
	ctx := accRoutingContext{
		Mode:                    accModeFull,
		Direction:               accDirectionOutbound,
		GeoIPReady:              true,
		DefaultExit:             defaultProxyGroupName,
		CNCIDRs:                 []string{"10.0.0.0/24"},
		DynamicWhiteDomainCIDRs: []string{"142.251.42.228/32"},
	}
	runtimeRules := runtimePolicyRules{
		ProxyCIDRs:   []string{"8.8.8.8/32"},
		ProxyDomains: []string{"video.example.com"},
	}

	got, shouldEmit := buildAccelerationRouteAddresses(ctx, runtimeRules, nil)
	if shouldEmit || len(got) != 0 {
		t.Fatalf("routeAddresses = %v shouldEmit=%t, want full auto-route without non-CN CIDR expansion", got, shouldEmit)
	}
}

func TestBuildAccelerationRouteExcludeAddressesFullModeDoesNotExpandCNSet(t *testing.T) {
	ctx := accRoutingContext{
		Mode:                    accModeFull,
		Direction:               accDirectionOutbound,
		GeoIPReady:              true,
		CNCIDRs:                 []string{"10.0.0.0/24", "10.0.1.0/24"},
		DynamicWhiteDomainCIDRs: []string{"142.251.42.228/32"},
	}
	runtimeRules := runtimePolicyRules{
		DirectCIDRs: []string{"198.51.100.5/32"},
		ProxyCIDRs:  []string{"8.8.8.8/32"},
	}

	got := buildAccelerationRouteExcludeAddresses(ctx, runtimeRules, nil)
	if len(got) != 1 || got[0] != "198.51.100.5/32" {
		t.Fatalf("route excludes = %v, want only explicit direct CIDRs", got)
	}
}

func TestBuildAccelerationRouteAddressesFullModeUsesAutoRouteWhenGeoIPNotReady(t *testing.T) {
	ctx := accRoutingContext{
		Mode:                    accModeFull,
		Direction:               accDirectionOutbound,
		GeoIPReady:              false,
		DefaultExit:             defaultProxyGroupName,
		DynamicWhiteDomainCIDRs: []string{"142.251.42.228/32"},
	}
	runtimeRules := runtimePolicyRules{
		ProxyDomains: []string{"www.google.com"},
	}

	got, shouldEmit := buildAccelerationRouteAddresses(ctx, runtimeRules, nil)
	if shouldEmit || len(got) != 0 {
		t.Fatalf("routeAddresses = %v shouldEmit=%t, want full auto-route while GeoIP rules degrade conservatively", got, shouldEmit)
	}
}

func TestBuildAccelerationRouteExcludesFullOutboundKeepsOnlyExplicitDirectCIDRs(t *testing.T) {
	ctx := accRoutingContext{
		Mode:        accModeFull,
		Direction:   accDirectionOutbound,
		DefaultExit: defaultProxyGroupName,
		CNCIDRs:     []string{"10.0.0.0/30"},
	}
	runtimeRules := runtimePolicyRules{
		ProxyCIDRs: []string{"10.0.0.1/32"},
		DirectCIDRs: []string{
			"198.51.100.9/32",
		},
	}

	got := buildAccelerationRouteExcludeAddresses(ctx, runtimeRules, nil)
	if len(got) != 1 || got[0] != "198.51.100.9/32" {
		t.Fatalf("route excludes = %v, want only explicit direct CIDRs", got)
	}
}

func TestAppendACCWhiteDNSNameserverPolicyRoutesWhiteDNSViaACCProxy(t *testing.T) {
	dir := t.TempDir()
	confDir := filepath.Join(dir, "conf.d")
	if err := os.MkdirAll(confDir, 0o755); err != nil {
		t.Fatalf("mkdir conf.d: %v", err)
	}
	if err := os.WriteFile(filepath.Join(confDir, "hk-domains.txt"), []byte("video.example.com\n*.suffix.example\n"), 0o644); err != nil {
		t.Fatalf("write acc domain file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(confDir, "hk-dns.txt"), []byte("8.8.8.8\n1.1.1.1\n"), 0o644); err != nil {
		t.Fatalf("write acc dns file: %v", err)
	}

	s := &supervisor{cfg: config{runtimeDir: dir, homeDir: dir}}
	s.routeResolver = &routeResolver{s: s}
	ctx := accRoutingContext{
		Mode:        accModeTargeted,
		DefaultExit: defaultProxyGroupName,
		Groups: []accRoutingGroup{{
			Group:     edgeAccGroup{Code: "HK", WhiteDomain: "hk-domains.txt", WhiteDNS: "hk-dns.txt"},
			ProxyName: "PROXY_HK",
		}},
	}
	runtimeRules := runtimePolicyRules{
		DirectDomainSuffixes: []string{"blocked.example.com"},
	}

	var sb strings.Builder
	appendAccelerationDNSOptions(&sb, ctx, runtimeRules, s.resolveACCDataFile)
	appendACCWhiteDNSNameserverPolicy(&sb, ctx, runtimeRules, s.resolveACCDataFile)
	got := sb.String()
	for _, want := range []string{
		"  enhanced-mode: fake-ip\n",
		"    - DOMAIN,video.example.com,real-ip\n",
		"    - DOMAIN-SUFFIX,suffix.example,real-ip\n",
		"  nameserver-policy:\n",
		"    \"video.example.com\":\n",
		"      - udp://8.8.8.8:53#PROXY_HK\n",
		"      - udp://1.1.1.1:53#PROXY_HK\n",
		"    \"+.suffix.example\":\n",
		"      - udp://8.8.8.8:53#PROXY_HK\n",
		"      - udp://1.1.1.1:53#PROXY_HK\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("DNS options missing %q:\n%s", want, got)
		}
	}
}

func TestAppendAccelerationDNSOptionsKeepsControlPlaneRealIP(t *testing.T) {
	ctx := accRoutingContext{Mode: accModeTargeted, DefaultExit: defaultProxyGroupName}
	runtimeRules := runtimePolicyRules{
		ProxyDomains: []string{
			"app.v4.oceanbluecloud.com",
			"video.example.com",
		},
	}
	bypass := controlPlaneBypassTargets{
		Domains: []string{"app.v4.oceanbluecloud.com", "ctrl.v4.oceanbluecloud.com"},
	}

	var sb strings.Builder
	appendAccelerationDNSOptions(&sb, ctx, runtimeRules, nil, bypass)
	got := sb.String()

	for _, want := range []string{
		"  enhanced-mode: fake-ip\n",
		"    - DOMAIN,app.v4.oceanbluecloud.com,real-ip\n",
		"    - DOMAIN,ctrl.v4.oceanbluecloud.com,real-ip\n",
		"    - DOMAIN,video.example.com,real-ip\n",
		"    - MATCH,fake-ip\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("DNS options missing %q in:\n%s", want, got)
		}
	}
}

func TestAppendControlPlaneDirectRulesPrecedesBusinessRules(t *testing.T) {
	bypass := controlPlaneBypassTargets{
		Domains: []string{"app.v4.oceanbluecloud.com"},
		CIDRs:   []string{"203.0.113.10/32"},
	}

	var sb strings.Builder
	appendControlPlaneDirectRules(&sb, bypass)
	appendProxyPolicyRulesWithProxy(&sb, runtimePolicyRules{ProxyDomains: []string{"app.v4.oceanbluecloud.com"}}, defaultProxyGroupName)
	got := sb.String()

	for _, want := range []string{
		"  - DOMAIN,app.v4.oceanbluecloud.com,DIRECT\n",
		"  - IP-CIDR,203.0.113.10/32,DIRECT,no-resolve\n",
		"  - DOMAIN,app.v4.oceanbluecloud.com,PROXY_DEFAULT\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("rules missing %q in:\n%s", want, got)
		}
	}
	assertRuleOrder(t, got,
		"DOMAIN,app.v4.oceanbluecloud.com,DIRECT",
		"DOMAIN,app.v4.oceanbluecloud.com,PROXY_DEFAULT",
	)
}

func TestBuildControlPlaneBypassTargetsUsesDynamicResolvedCIDRs(t *testing.T) {
	bypass := buildControlPlaneBypassTargets(
		[]string{"http://app.v4.oceanbluecloud.com", "http://ctrl.v4.oceanbluecloud.com"},
		[]string{"203.0.113.10/32", "2001:db8::1/128"},
	)

	for _, want := range []string{"app.v4.oceanbluecloud.com", "ctrl.v4.oceanbluecloud.com", "bss.v4.oceanbluecloud.com"} {
		if !stringSliceContains(bypass.Domains, want) {
			t.Fatalf("control-plane domains %v missing %q", bypass.Domains, want)
		}
	}
	for _, want := range []string{"203.0.113.10/32", "2001:db8::1/128"} {
		if !stringSliceContains(bypass.CIDRs, want) {
			t.Fatalf("control-plane cidrs %v missing dynamic %q", bypass.CIDRs, want)
		}
	}
	for _, forbidden := range []string{"120.77.92.127/32", "112.74.102.10/32"} {
		if stringSliceContains(bypass.CIDRs, forbidden) {
			t.Fatalf("control-plane cidrs %v must not contain hard-coded production IP %q", bypass.CIDRs, forbidden)
		}
	}
}

func TestBuildControlPlaneBypassTargetsRejectsFakeIPCIDRs(t *testing.T) {
	bypass := buildControlPlaneBypassTargets(
		[]string{"http://app.v4.oceanbluecloud.com"},
		[]string{"198.18.0.2/32", "198.18.0.0/16", "203.0.113.10/32"},
	)

	for _, forbidden := range []string{"198.18.0.2/32", "198.18.0.0/16"} {
		if stringSliceContains(bypass.CIDRs, forbidden) {
			t.Fatalf("control-plane cidrs %v must not contain fake-ip bypass %q", bypass.CIDRs, forbidden)
		}
	}
	if !stringSliceContains(bypass.CIDRs, "203.0.113.10/32") {
		t.Fatalf("control-plane cidrs %v missing non-fake dynamic cidr", bypass.CIDRs)
	}
}

func TestAppendAccelerationDNSOptionsUsesSpecificWhiteBeforeDirectParent(t *testing.T) {
	ctx := accRoutingContext{Mode: accModeTargeted, DefaultExit: defaultProxyGroupName}
	runtimeRules := runtimePolicyRules{
		DirectDomains: []string{"baidu.com"},
		ProxyDomains:  []string{"www.baidu.com"},
	}

	var sb strings.Builder
	appendAccelerationDNSOptions(&sb, ctx, runtimeRules, nil)
	got := sb.String()

	assertRuleOrder(t, got,
		"DOMAIN,baidu.com,real-ip",
		"DOMAIN,www.baidu.com,real-ip",
		"MATCH,fake-ip",
	)
}

func TestAppendAccelerationDNSOptionsDropsExactWhiteWhenAlsoDirect(t *testing.T) {
	ctx := accRoutingContext{Mode: accModeTargeted, DefaultExit: defaultProxyGroupName}
	runtimeRules := runtimePolicyRules{
		DirectDomains: []string{"www.baidu.com"},
		ProxyDomains:  []string{"www.baidu.com"},
	}

	var sb strings.Builder
	appendAccelerationDNSOptions(&sb, ctx, runtimeRules, nil)
	got := sb.String()

	if strings.Contains(got, "DOMAIN,www.baidu.com,fake-ip") {
		t.Fatalf("DNS options should drop exact fake-ip duplicate when direct-listed:\n%s", got)
	}
	if strings.Count(got, "DOMAIN,www.baidu.com,real-ip") != 1 || !strings.Contains(got, "MATCH,fake-ip") {
		t.Fatalf("DNS options should keep one real-ip override and fake-ip default:\n%s", got)
	}
}

func TestAppendACCWhiteDNSNameserverPolicySkipsExactBlacklistedDomain(t *testing.T) {
	dir := t.TempDir()
	confDir := filepath.Join(dir, "conf.d")
	if err := os.MkdirAll(confDir, 0o755); err != nil {
		t.Fatalf("mkdir conf.d: %v", err)
	}
	if err := os.WriteFile(filepath.Join(confDir, "domains.txt"), []byte("www.baidu.com\n"), 0o644); err != nil {
		t.Fatalf("write acc domain file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(confDir, "dns.txt"), []byte("8.8.8.8\n"), 0o644); err != nil {
		t.Fatalf("write acc dns file: %v", err)
	}
	s := &supervisor{cfg: config{runtimeDir: dir, homeDir: dir}}
	s.routeResolver = &routeResolver{s: s}
	ctx := accRoutingContext{Mode: accModeTargeted, DefaultExit: defaultProxyGroupName}
	ctx.Groups = []accRoutingGroup{{
		Group:     edgeAccGroup{Code: "HK", WhiteDomain: "domains.txt", WhiteDNS: "dns.txt"},
		ProxyName: "PROXY_HK",
	}}
	runtimeRules := runtimePolicyRules{
		DirectDomains: []string{"www.baidu.com"},
	}

	var sb strings.Builder
	appendACCWhiteDNSNameserverPolicy(&sb, ctx, runtimeRules, s.resolveACCDataFile)
	got := sb.String()

	if got != "" {
		t.Fatalf("nameserver-policy should skip exact blacklisted domains, got:\n%s", got)
	}
}

func TestAppendAccelerationDNSOptionsFullModeUsesRedirHost(t *testing.T) {
	ctx := accRoutingContext{Mode: accModeFull, Direction: accDirectionOutbound, DefaultExit: defaultProxyGroupName}
	runtimeRules := runtimePolicyRules{
		ProxyDomains:  []string{"video.example.com"},
		DirectDomains: []string{"ads.example.com"},
	}

	var sb strings.Builder
	appendAccelerationDNSOptions(&sb, ctx, runtimeRules, nil)
	got := sb.String()
	if got != "  enhanced-mode: redir-host\n" {
		t.Fatalf("DNS options = %q, want redir-host because fake-ip is not used", got)
	}
}

func TestAppendAccelerationDNSOptionsFlowL3UsesFakeIPInFullMode(t *testing.T) {
	ctx := accRoutingContext{Mode: accModeFull, Direction: accDirectionOutbound, DefaultExit: defaultProxyGroupName}
	runtimeRules := runtimePolicyRules{
		ProxyDomains:  []string{"video.example.com"},
		DirectDomains: []string{"ads.example.com"},
	}

	var sb strings.Builder
	appendAccelerationDNSOptionsForPayloadMode(&sb, "flow_over_l3", ctx, runtimeRules, nil)
	got := sb.String()
	for _, want := range []string{
		"  enhanced-mode: fake-ip\n",
		"  fake-ip-range: " + accelerationFakeIPRange + "\n",
		"    - DOMAIN,ads.example.com,real-ip\n",
		"    - DOMAIN,video.example.com,real-ip\n",
		"    - MATCH,fake-ip\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("FlowL3 DNS options missing %q:\n%s", want, got)
		}
	}
}

func TestAccelerationTunAutoRouteDisabledWhenScopedRouteAddressIsEmpty(t *testing.T) {
	if accelerationTunAutoRoute(true, nil) {
		t.Fatal("auto-route enabled for scoped empty route-address, want disabled")
	}
	if !accelerationTunAutoRoute(true, []string{"203.0.113.10/32"}) {
		t.Fatal("auto-route disabled for scoped non-empty route-address, want enabled")
	}
	if !accelerationTunAutoRoute(false, nil) {
		t.Fatal("auto-route disabled for unscoped mode, want enabled")
	}
}

func TestAccelerationTunStrictRouteDisabledForWindowsScopedDNSHijack(t *testing.T) {
	if accelerationTunStrictRoute(true) {
		t.Fatal("strict-route enabled for fake-ip domains, want disabled for Windows scoped DNS hijack")
	}
	if accelerationTunStrictRoute(false) {
		t.Fatal("strict-route enabled without fake-ip domains, want disabled")
	}
}

func TestDNSUpstreamsBypassRulesAndTunRoutes(t *testing.T) {
	if got := dnsServerForInfrastructure("system"); got != "system://" {
		t.Fatalf("dnsServerForInfrastructure = %q, want system://", got)
	}
	if got := dnsServerForInfrastructure("udp://1.1.1.1#RULES"); got != "udp://1.1.1.1" {
		t.Fatalf("dnsServerForInfrastructure should strip rules marker, got %q", got)
	}

	got := buildDNSRouteExcludeAddresses("system", "udp://1.1.1.1:53", "8.8.8.8", "https://dns.example.com/dns-query")
	for _, want := range []string{"8.8.8.8/32", "1.1.1.1/32"} {
		if !stringSliceContains(got, want) {
			t.Fatalf("DNS route excludes %v missing %q", got, want)
		}
	}
	for _, forbidden := range []string{"dns.example.com/32", "udp://1.1.1.1:53/32"} {
		if stringSliceContains(got, forbidden) {
			t.Fatalf("DNS route excludes %v unexpectedly contain %q", got, forbidden)
		}
	}
}

func TestCoreDNSRouteExcludesDoNotBypassHijackEntrypoints(t *testing.T) {
	plan := buildDomainFakeIPDNSPlanFromSystemServers(true, []string{
		"114.114.114.114",
		"180.76.76.76",
		"8.8.8.8",
		"198.18.0.2",
	})
	if !plan.Enabled {
		t.Fatal("plan disabled, want enabled")
	}

	got := buildCoreDNSRouteExcludeAddresses(plan, "system", "system", accRoutingContext{Mode: accModeFull, DefaultExit: defaultProxyGroupName}, runtimePolicyRules{}, nil)
	for _, forbidden := range []string{"114.114.114.114/32", "180.76.76.76/32", "8.8.8.8/32", "198.18.0.2/32"} {
		if stringSliceContains(got, forbidden) {
			t.Fatalf("core DNS route excludes %v must not bypass hijack entrypoint %q", got, forbidden)
		}
	}
	for _, want := range plan.UpstreamExcludeCIDRs {
		if !stringSliceContains(got, want) {
			t.Fatalf("core DNS route excludes %v missing upstream exclude %q", got, want)
		}
	}
}

func TestFullTunnelDNSUsesRuleRoutedCleanUpstreams(t *testing.T) {
	origDiscover := discoverSystemDNSServers
	discoverSystemDNSServers = func(context.Context) []string {
		return []string{"100.63.1.47", "192.168.55.1"}
	}
	defer func() { discoverSystemDNSServers = origDiscover }()

	plan := windowsDomainFakeIPDNSPlan{
		Enabled:              true,
		HijackCIDRs:          []string{"114.114.114.114/32", "180.76.76.76/32", "8.8.8.8/32"},
		UpstreamServers:      []string{"udp://223.5.5.5:53", "udp://119.29.29.29:53"},
		UpstreamExcludeCIDRs: []string{"223.5.5.5/32", "119.29.29.29/32"},
	}

	nameserver, fallback := selectCoreDNSUpstreams(
		accRoutingContext{Mode: accModeFullTunnel, DefaultExit: defaultProxyGroupName},
		plan,
		"223.5.5.5",
		"119.29.29.29",
	)

	for _, got := range []string{nameserver, fallback} {
		if !strings.Contains(got, "#RULES") {
			t.Fatalf("full tunnel DNS upstream %q should be routed by rules", got)
		}
		if strings.Contains(got, "223.5.5.5") || strings.Contains(got, "119.29.29.29") {
			t.Fatalf("full tunnel DNS upstream %q must not use local domestic DNS", got)
		}
	}

	excludes := buildCoreDNSRouteExcludeAddresses(
		plan,
		"223.5.5.5",
		"119.29.29.29",
		accRoutingContext{Mode: accModeFullTunnel, DefaultExit: defaultProxyGroupName},
		runtimePolicyRules{},
		nil,
	)
	for _, forbidden := range []string{"223.5.5.5/32", "119.29.29.29/32", "1.1.1.1/32", "8.8.8.8/32"} {
		if stringSliceContains(excludes, forbidden) {
			t.Fatalf("full tunnel DNS route excludes %v should not force DNS upstream %q direct", excludes, forbidden)
		}
	}
	if !stringSliceContains(excludes, "192.168.55.1/32") {
		t.Fatalf("full tunnel route excludes %v missing physical control-plane DNS", excludes)
	}
	if stringSliceContains(excludes, "100.63.1.47/32") {
		t.Fatalf("full tunnel route excludes %v must not include TUN virtual DNS", excludes)
	}
}

func TestFullTunnelCleanDNSAvoidsControlPlanePhysicalDNS(t *testing.T) {
	got := fullTunnelRuleDNSUpstreamsExcluding([]string{"1.1.1.1", "8.8.8.8"})
	if len(got) < 2 {
		t.Fatalf("fullTunnelRuleDNSUpstreamsExcluding = %v, want at least two upstreams", got)
	}
	for _, upstream := range got {
		if strings.Contains(upstream, "1.1.1.1") || strings.Contains(upstream, "8.8.8.8") {
			t.Fatalf("full tunnel upstream %q should avoid control-plane physical DNS", upstream)
		}
		if !strings.Contains(upstream, "#RULES") {
			t.Fatalf("full tunnel upstream %q should keep #RULES", upstream)
		}
	}
}

func TestSplitModesKeepScopedDNSHijackPlanUpstreams(t *testing.T) {
	plan := windowsDomainFakeIPDNSPlan{
		Enabled:              true,
		HijackCIDRs:          []string{"114.114.114.114/32"},
		UpstreamServers:      []string{"udp://223.5.5.5:53", "udp://119.29.29.29:53"},
		UpstreamExcludeCIDRs: []string{"223.5.5.5/32", "119.29.29.29/32"},
	}

	for _, mode := range []int{accModeTargeted, accModeFull} {
		nameserver, fallback := selectCoreDNSUpstreams(
			accRoutingContext{Mode: mode, DefaultExit: defaultProxyGroupName},
			plan,
			"system",
			"system",
		)
		if nameserver != "udp://223.5.5.5:53" || fallback != "udp://119.29.29.29:53" {
			t.Fatalf("mode=%d DNS upstreams = %q/%q, want scoped plan upstreams", mode, nameserver, fallback)
		}
		if strings.Contains(nameserver, "#RULES") || strings.Contains(fallback, "#RULES") {
			t.Fatalf("mode=%d DNS upstreams should not switch to full tunnel rule routing: %q/%q", mode, nameserver, fallback)
		}
	}
}

func TestACCWhiteDNSRouteExcludeAddressesDoNotBypassACCProxy(t *testing.T) {
	dir := t.TempDir()
	confDir := filepath.Join(dir, "conf.d")
	if err := os.MkdirAll(confDir, 0o755); err != nil {
		t.Fatalf("mkdir conf.d: %v", err)
	}
	if err := os.WriteFile(filepath.Join(confDir, "domains.txt"), []byte("www.google.com\n"), 0o644); err != nil {
		t.Fatalf("write acc domain file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(confDir, "dns.txt"), []byte("8.218.222.173\n47.251.184.18\n"), 0o644); err != nil {
		t.Fatalf("write acc dns file: %v", err)
	}

	s := &supervisor{cfg: config{runtimeDir: dir, homeDir: dir}}
	s.routeResolver = &routeResolver{s: s}
	ctx := accRoutingContext{
		Mode:        accModeFull,
		DefaultExit: defaultProxyGroupName,
		Groups: []accRoutingGroup{{
			Group:     edgeAccGroup{Code: "US", WhiteDomain: "domains.txt", WhiteDNS: "dns.txt"},
			ProxyName: "PROXY_US",
		}},
	}

	got := buildACCWhiteDNSRouteExcludeAddresses(ctx, runtimePolicyRules{}, s.resolveACCDataFile)
	for _, want := range []string{"8.218.222.173/32", "47.251.184.18/32"} {
		if stringSliceContains(got, want) {
			t.Fatalf("white DNS route excludes %v should not include %q", got, want)
		}
	}
}

func TestControlPlaneDNSCandidatesAreTUNRouteExcluded(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows control-plane DNS route excludes are Windows-specific")
	}

	origDiscover := discoverSystemDNSServers
	discoverSystemDNSServers = func(context.Context) []string {
		return []string{"100.63.1.47", "198.18.0.2", "192.168.55.1", "8.8.8.8"}
	}
	defer func() { discoverSystemDNSServers = origDiscover }()

	got := buildControlPlaneDNSRouteExcludeAddresses()
	for _, want := range []string{"192.168.55.1/32", "8.8.8.8/32"} {
		if !stringSliceContains(got, want) {
			t.Fatalf("control-plane DNS route excludes %v missing physical DNS %q", got, want)
		}
	}
	for _, forbidden := range []string{"100.63.1.47/32", "198.18.0.2/32"} {
		if stringSliceContains(got, forbidden) {
			t.Fatalf("control-plane DNS route excludes %v must not include virtual DNS %q", got, forbidden)
		}
	}
}

func TestParseSystemDNSServerOutput(t *testing.T) {
	output := `
ServerAddresses
---------------
{114.114.114.114, 180.76.76.76}
2001:4860:4860::8888
fec0:0:0:ffff::1%1
not-an-ip
114.114.114.114
`
	got := parseSystemDNSServerOutput(output)
	want := []string{"114.114.114.114", "180.76.76.76", "2001:4860:4860::8888", "fec0:0:0:ffff::1"}
	for _, one := range want {
		if !stringSliceContains(got, one) {
			t.Fatalf("system DNS output parsed %v missing %q", got, one)
		}
	}
	if countString(got, "114.114.114.114") != 1 {
		t.Fatalf("system DNS output parsed duplicates: %v", got)
	}
}

func TestSystemDNSServerRouteExcludeCIDRs(t *testing.T) {
	got := systemDNSServerRouteExcludeCIDRs([]string{
		"114.114.114.114",
		"180.76.76.76",
		"2001:4860:4860::8888",
		"not-an-ip",
		"114.114.114.114",
	})
	for _, want := range []string{"114.114.114.114/32", "180.76.76.76/32", "2001:4860:4860::8888/128"} {
		if !stringSliceContains(got, want) {
			t.Fatalf("system DNS route excludes %v missing %q", got, want)
		}
	}
	if countString(got, "114.114.114.114/32") != 1 {
		t.Fatalf("system DNS route excludes contain duplicate: %v", got)
	}
}

func TestWindowsDomainFakeIPDNSPlanAvoidsHijackedSystemDNSAsUpstream(t *testing.T) {
	plan := buildDomainFakeIPDNSPlanFromSystemServers(true, []string{"223.5.5.5", "180.76.76.76"})
	if !plan.Enabled {
		t.Fatal("plan disabled, want enabled")
	}
	for _, want := range []string{"223.5.5.5/32", "180.76.76.76/32"} {
		if !stringSliceContains(plan.HijackCIDRs, want) {
			t.Fatalf("hijack CIDRs %v missing %q", plan.HijackCIDRs, want)
		}
	}
	for _, upstream := range plan.UpstreamServers {
		if strings.Contains(upstream, "223.5.5.5") || strings.Contains(upstream, "180.76.76.76") {
			t.Fatalf("upstream %q must avoid hijacked system DNS servers: %+v", upstream, plan)
		}
		if strings.Contains(upstream, "system://") {
			t.Fatalf("upstream must not use system:// while hijack is active: %+v", plan)
		}
	}
	for _, forbidden := range []string{"223.5.5.5/32", "180.76.76.76/32"} {
		if stringSliceContains(plan.UpstreamExcludeCIDRs, forbidden) {
			t.Fatalf("upstream excludes %v must not exclude hijacked DNS %q", plan.UpstreamExcludeCIDRs, forbidden)
		}
	}
	if len(plan.UpstreamExcludeCIDRs) == 0 {
		t.Fatalf("upstream excludes empty: %+v", plan)
	}
}

func TestLocalVNetTUNDNSServersUsesNextIPv4Address(t *testing.T) {
	got := localVNetTUNDNSServers(netip.MustParseAddr("100.63.1.46"))
	if len(got) != 1 || got[0] != "100.63.1.47" {
		t.Fatalf("local VNet TUN DNS servers = %v, want [100.63.1.47]", got)
	}
	if got := localVNetTUNDNSServers(netip.MustParseAddr("2001:db8::1")); len(got) != 0 {
		t.Fatalf("IPv6 local VNet TUN DNS servers = %v, want empty", got)
	}
}

func TestWindowsBusinessDNSPlanIncludesLocalVNetTUNDNS(t *testing.T) {
	plan := buildDomainFakeIPDNSPlanFromSystemServers(true, []string{"198.18.0.2", "100.63.1.47"})
	if !plan.Enabled {
		t.Fatal("plan disabled, want enabled")
	}
	for _, want := range []string{"198.18.0.2/32", "100.63.1.47/32"} {
		if !stringSliceContains(plan.HijackCIDRs, want) {
			t.Fatalf("hijack CIDRs %v missing %q", plan.HijackCIDRs, want)
		}
	}
	for _, want := range []string{"100.63.1.47:53", "tcp://100.63.1.47:53"} {
		if !stringSliceContains(plan.HijackRules, want) {
			t.Fatalf("hijack rules %v missing %q", plan.HijackRules, want)
		}
	}
}

func TestBuildSystemDNSRouteExcludeAddressesOnlyForSystemDNS(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows system DNS discovery is only wired on Windows")
	}
	orig := discoverSystemDNSServers
	defer func() { discoverSystemDNSServers = orig }()

	calls := 0
	discoverSystemDNSServers = func(context.Context) []string {
		calls++
		return []string{"114.114.114.114", "180.76.76.76"}
	}

	got := buildSystemDNSRouteExcludeAddresses("system://")
	for _, want := range []string{"114.114.114.114/32", "180.76.76.76/32"} {
		if !stringSliceContains(got, want) {
			t.Fatalf("system DNS route excludes %v missing %q", got, want)
		}
	}
	if calls != 1 {
		t.Fatalf("system DNS discovery calls = %d, want 1", calls)
	}

	got = buildSystemDNSRouteExcludeAddresses("udp://1.1.1.1:53")
	if len(got) != 0 {
		t.Fatalf("explicit DNS unexpectedly triggered system DNS route excludes: %v", got)
	}
	if calls != 1 {
		t.Fatalf("system DNS discovery called for explicit DNS, calls = %d", calls)
	}
}

func countString(items []string, want string) int {
	n := 0
	for _, item := range items {
		if item == want {
			n++
		}
	}
	return n
}

func TestBuildAccRoutingGroupsDefaultsAndNames(t *testing.T) {
	groups := buildAccRoutingGroups([]edgeAccGroup{
		{Name: "Hong Kong", Code: "HK"},
		{Name: "United States", Code: "us-west", Default: true},
	})

	if len(groups) != 2 {
		t.Fatalf("groups len = %d, want 2", len(groups))
	}
	if groups[0].ProxyName != "PROXY_HK" {
		t.Fatalf("groups[0].ProxyName = %q", groups[0].ProxyName)
	}
	if groups[1].ProxyName != "PROXY_US_WEST" || !groups[1].IsDefault {
		t.Fatalf("groups[1] = %+v, want PROXY_US_WEST default", groups[1])
	}

	groups = buildAccRoutingGroups([]edgeAccGroup{{Code: "JP"}, {Code: "SG"}})
	if !groups[0].IsDefault || groups[1].IsDefault {
		t.Fatalf("default fallback = %+v, want first group only", groups)
	}
}

func TestDecodeACCGroupPolicyRulesFromFiles(t *testing.T) {
	dir := t.TempDir()
	confDir := filepath.Join(dir, "conf.d")
	if err := os.MkdirAll(confDir, 0o755); err != nil {
		t.Fatalf("mkdir conf.d: %v", err)
	}
	for name, body := range map[string]string{
		"domains.txt": "*.google.com\napi.example.com\n",
		"dns.txt":     "dns.example.com\n",
		"ips.txt":     "8.8.8.8\n1.1.1.0/24\n",
	} {
		if err := os.WriteFile(filepath.Join(confDir, name), []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	s := &supervisor{cfg: config{runtimeDir: dir, homeDir: dir}}
	s.routeResolver = &routeResolver{s: s}
	rules := decodeACCGroupPolicyRules(edgeAccGroup{
		Code:        "US",
		WhiteDomain: "domains.txt",
		WhiteDNS:    "dns.txt",
		WhiteIP:     "ips.txt",
	}, s.resolveACCDataFile)

	var sb strings.Builder
	appendProxyPolicyRulesWithProxy(&sb, rules, "PROXY_US")
	got := sb.String()
	for _, want := range []string{
		"  - DOMAIN-SUFFIX,google.com,PROXY_US\n",
		"  - DOMAIN,api.example.com,PROXY_US\n",
		"  - IP-CIDR,8.8.8.8/32,PROXY_US,no-resolve\n",
		"  - IP-CIDR,1.1.1.0/24,PROXY_US,no-resolve\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("ACC rules missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "dns.example.com") {
		t.Fatalf("ACC rules should not treat WhiteDNS as business domain:\n%s", got)
	}
}

func TestAppendAccelerationPolicyRulesOrderAndFullTunnelSkip(t *testing.T) {
	dir := t.TempDir()
	confDir := filepath.Join(dir, "conf.d")
	if err := os.MkdirAll(confDir, 0o755); err != nil {
		t.Fatalf("mkdir conf.d: %v", err)
	}
	if err := os.WriteFile(filepath.Join(confDir, "us-domains.txt"), []byte("*.google.com\n"), 0o644); err != nil {
		t.Fatalf("write acc domain file: %v", err)
	}

	s := &supervisor{cfg: config{runtimeDir: dir, homeDir: dir}}
	s.routeResolver = &routeResolver{s: s}
	runtimeRules := runtimePolicyRules{
		DirectDomains: []string{"ads.example.com"},
		ProxyDomains:  []string{"global.example.com"},
	}
	ctx := accRoutingContext{
		Mode:        accModeTargeted,
		DefaultExit: defaultProxyGroupName,
		DynamicWhiteDomainRules: []accResolvedWhiteDomainRule{{
			Domain: "www.google.com",
			CIDR:   "142.251.42.228/32",
			Proxy:  "PROXY_US",
		}},
		Groups: []accRoutingGroup{{
			Group:     edgeAccGroup{Code: "US", WhiteDomain: "us-domains.txt"},
			ProxyName: "PROXY_US",
		}},
	}

	var sb strings.Builder
	appendAccelerationPolicyRules(&sb, ctx, runtimeRules, s.resolveACCDataFile)
	got := sb.String()
	assertRuleOrder(t, got,
		"DOMAIN,ads.example.com,DIRECT",
		"IP-CIDR,142.251.42.228/32,PROXY_US,no-resolve",
		"DOMAIN-SUFFIX,google.com,PROXY_US",
		"DOMAIN,global.example.com,PROXY_DEFAULT",
	)

	sb.Reset()
	ctx.Mode = accModeFullTunnel
	appendAccelerationPolicyRules(&sb, ctx, runtimeRules, s.resolveACCDataFile)
	if got := sb.String(); got != "" {
		t.Fatalf("full tunnel policy rules = %q, want empty", got)
	}
}

func TestRenderCoreConfigMode0IgnoresNonEmptyBusinessPolicyFiles(t *testing.T) {
	dir := t.TempDir()
	confDir := filepath.Join(dir, "conf.d")
	if err := os.MkdirAll(confDir, 0o755); err != nil {
		t.Fatalf("mkdir conf.d: %v", err)
	}
	for name, body := range map[string]string{
		"us-black-domain.txt": "blocked.example.com\n",
		"us-white-domain.txt": "accelerated.example.com\n",
	} {
		if err := os.WriteFile(filepath.Join(confDir, name), []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	now := time.Now()
	route40, ok := nelAddrToRouteLabel("19.13.0")
	if !ok {
		t.Fatal("derive route label")
	}
	s := &supervisor{
		cfg: config{
			runtimeDir:           dir,
			homeDir:              dir,
			tunStack:             "mixed",
			routeResolverTimeout: time.Second,
			ipSNCacheTTL:         time.Minute,
			snNELCacheTTL:        time.Minute,
		},
		registeredSerial: "client-sn",
		lastBlackWhiteRules: runtimePolicyRules{
			DirectDomains: []string{"runtime-blocked.example.com"},
			ProxyDomains:  []string{"runtime-accelerated.example.com"},
		},
	}
	acc := edgeAccConfigUpdate{
		Mode:      accModeFullTunnel,
		Direction: accDirectionOutbound,
		Groups: []edgeAccGroup{{
			Code:        "US",
			Default:     true,
			ExportList:  []string{"exit-us"},
			WhiteDomain: "us-white-domain.txt",
			BlackDomain: "us-black-domain.txt",
		}},
		VnetIP: &edgeVNetIPUpdate{VNetIP: "100.63.1.46"},
	}
	s.routeResolver = &routeResolver{
		s:         s,
		accConfig: acc,
		vnetConfig: edgeVNetIPUpdate{
			VNetIP:     "100.63.1.46",
			ExportEdge: []edgeVNetIPExport{{Serial: "exit-us", Code: "US"}},
		},
		lastGoodRoutes: map[string]persistedACCRouteState{
			"exit-us": {
				RegisteredSerial: "client-sn",
				SN:               "exit-us",
				NEL:              "19.13.0",
				Route40:          route40,
				RouteExt:         uint8((route40 >> 32) & 0xff),
				RouteLabel:       uint32(route40 & 0xffffffff),
				RouteSource:      "unit-test",
				UpdatedAt:        now,
			},
		},
		snNELCache:     make(map[string]snNELCacheEntry),
		accRouteStates: make(map[string]accRouteState),
	}
	payload := map[string]any{
		"Links": []any{map[string]any{
			"Name":       "nc",
			"RemoteIp":   "203.0.113.10",
			"RemotePort": 443,
			"TunnelId":   1,
			"LinkId":     1,
			"RouteLabel": route40,
		}},
		"EdgeRoute": []any{map[string]any{
			"DestPrefix": "0.0.0.0/0",
			"RouteLabel": route40,
		}},
		"EdgeRouteLabelFwdEntry": []any{map[string]any{
			"RouteLabel":     route40,
			"IsDefault":      true,
			"NexthopTunnels": []any{map[string]any{"TunnelId": 1}},
		}},
	}

	raw, err := s.renderCoreConfigYAMLFromPayload(payload, payload, "19.13.0")
	if err != nil {
		t.Fatalf("render Mode 0 config: %v", err)
	}
	got := string(raw)
	if !strings.Contains(got, "  - MATCH,PROXY_DEFAULT\n") {
		t.Fatalf("Mode 0 tail rule missing:\n%s", got)
	}
	for _, forbidden := range []string{
		"blocked.example.com",
		"accelerated.example.com",
		"runtime-blocked.example.com",
		"runtime-accelerated.example.com",
	} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("Mode 0 YAML contains ignored business policy %q:\n%s", forbidden, got)
		}
	}

	statusRaw, err := os.ReadFile(filepath.Join(dir, "blackwhite-policy-normalized.json"))
	if err != nil {
		t.Fatalf("read Mode 0 policy status: %v", err)
	}
	if !strings.Contains(string(statusRaw), `"renderReason": "mode-0-ignored"`) {
		t.Fatalf("Mode 0 policy status missing ignored reason:\n%s", statusRaw)
	}
}

func assertRuleOrder(t *testing.T, got string, wantInOrder ...string) {
	t.Helper()

	prev := -1
	for _, want := range wantInOrder {
		idx := strings.Index(got, want)
		if idx < 0 {
			t.Fatalf("rules missing %q in:\n%s", want, got)
		}
		if idx <= prev {
			t.Fatalf("rule %q appeared out of order in:\n%s", want, got)
		}
		prev = idx
	}
}

func writeHealthyGeoIPMetaDB(t *testing.T, path string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir geoip dir: %v", err)
	}
	data := make([]byte, 2048)
	copy(data[len(data)-64:], []byte("\xab\xcd\xefMaxMind.com"))
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write test geoip metadb: %v", err)
	}
}
