package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestNormalizeGLXDataPayloadMode(t *testing.T) {
	for _, test := range []struct {
		input string
		want  string
		ok    bool
	}{
		{input: "", want: "raw_ip", ok: true},
		{input: " RAW_IP ", want: "raw_ip", ok: true},
		{input: "FLOW_OVER_L3", want: "flow_over_l3", ok: true},
		{input: "flow", ok: false},
	} {
		got, err := normalizeGLXDataPayloadMode(test.input)
		if test.ok && err != nil {
			t.Fatalf("normalize %q: %v", test.input, err)
		}
		if !test.ok && err == nil {
			t.Fatalf("normalize %q unexpectedly succeeded", test.input)
		}
		if got != test.want {
			t.Fatalf("normalize %q = %q, want %q", test.input, got, test.want)
		}
	}
}

func TestValidateFlowL3TransportLinksRequiresOnePhysicalSession(t *testing.T) {
	link := ncLink{RemoteIP: "203.0.113.10", RemotePort: 2288, TunnelID: 275, LinkID: 276}
	if err := validateFlowL3TransportLinks("flow_over_l3", []ncLink{link}); err != nil {
		t.Fatalf("one FlowL3 transport rejected: %v", err)
	}
	if err := validateFlowL3TransportLinks("flow_over_l3", []ncLink{link, link}); err == nil {
		t.Fatal("multiple physical FlowL3 transports unexpectedly accepted")
	}
	if err := validateFlowL3TransportLinks("raw_ip", []ncLink{link, link}); err != nil {
		t.Fatalf("legacy raw_ip transport validation changed: %v", err)
	}
}

func TestBindFlowL3ExitRoutesReturnsPendingForMissingRoute(t *testing.T) {
	_, err := bindFlowL3ExitRoutes([]accExitTarget{{Code: "HK", SN: "sn-hk", Generation: 9}}, func(string) (accRouteState, bool) {
		return accRouteState{}, false
	})
	var pending *routePendingError
	if !errors.As(err, &pending) {
		t.Fatalf("missing route error = %v, want routePendingError", err)
	}
	if !strings.Contains(pending.Error(), "HK") {
		t.Fatalf("pending error = %q, want exit detail", pending.Error())
	}
}

func TestRequiredACCExitCodesFollowRenderedPolicy(t *testing.T) {
	ctx := accRoutingContext{
		Mode:        accModeTargeted,
		DefaultExit: defaultProxyGroupName,
		Groups: []accRoutingGroup{
			{Group: edgeAccGroup{Code: "HK", WhiteDomain: "www.gov.hk", WhiteDNS: "8.8.8.8"}, ProxyName: "PROXY_HK"},
			{Group: edgeAccGroup{Code: "US", Default: true}, ProxyName: "PROXY_US", IsDefault: true},
		},
		ExitTargets: []accExitTarget{
			{Code: "HK", ProxyName: "PROXY_HK", SN: "sn-hk", Generation: 9},
			{Code: "US", ProxyName: "PROXY_US", SN: "sn-us", Generation: 9, IsDefault: true},
		},
		DynamicWhiteDomainRules: []accResolvedWhiteDomainRule{{
			Domain: "www.gov.hk", Proxy: "PROXY_HK", ExitCode: "HK", ExitSN: "sn-hk", Generation: 9,
		}},
	}

	got := requiredACCExitCodes(ctx, runtimePolicyRules{}, nil)
	if len(got) != 1 || got[0] != "HK" {
		t.Fatalf("targeted required exits = %v, want [HK]", got)
	}

	ctx.Mode = accModeFull
	got = requiredACCExitCodes(ctx, runtimePolicyRules{}, nil)
	if len(got) != 2 || got[0] != "HK" || got[1] != "US" {
		t.Fatalf("full required exits = %v, want [HK US]", got)
	}

	got = requiredACCExitCodes(ctx, runtimePolicyRules{ProxyDomains: []string{"global.example"}}, nil)
	if len(got) != 2 {
		t.Fatalf("global proxy required exits = %v, want both default and HK", got)
	}
}

func TestBindFlowL3ExitRoutesRequiresEveryTarget(t *testing.T) {
	targets := []accExitTarget{
		{Code: "HK", SN: "sn-hk", Generation: 9},
		{Code: "US", SN: "sn-us", Generation: 9, IsDefault: true},
	}
	states := map[string]accRouteState{
		"sn-hk": {Status: string(routeReadyOK), NEL: "19.13.0", Route40: 19923152, RouteLabel: 19923152},
		"sn-us": {Status: string(routeReadyOK), NEL: "19.17.0", Route40: 19923216, RouteLabel: 19923216},
	}
	bound, err := bindFlowL3ExitRoutes(targets, func(sn string) (accRouteState, bool) {
		state, ok := states[sn]
		return state, ok
	})
	if err != nil {
		t.Fatalf("bind routes: %v", err)
	}
	if bound[0].NEL != "19.13.0" || bound[0].RouteLabel != 19923152 {
		t.Fatalf("HK target = %+v", bound[0])
	}
	if bound[1].NEL != "19.17.0" || bound[1].RouteLabel != 19923216 {
		t.Fatalf("US target = %+v", bound[1])
	}

	delete(states, "sn-hk")
	if _, err := bindFlowL3ExitRoutes(targets, func(sn string) (accRouteState, bool) {
		state, ok := states[sn]
		return state, ok
	}); err == nil {
		t.Fatal("missing HK route unexpectedly accepted")
	}
}

func TestAppendGLXFlowL3ProxyOptionsRendersPinnedTarget(t *testing.T) {
	builder := &strings.Builder{}
	err := appendGLXFlowL3ProxyOptions(builder, "flow_over_l3", "100.63.1.46/32", 1400, accExitTarget{
		Code: "US", SN: "sn-us", NEL: "19.17.0", RouteExt: 0, RouteLabel: 19923216, Generation: 9,
	})
	if err != nil {
		t.Fatalf("append flow-l3 proxy options: %v", err)
	}
	output := builder.String()
	for _, want := range []string{
		"glx-data-payload-mode: flow_over_l3",
		"flow-l3-local-address: \"100.63.1.46/32\"",
		"flow-l3-mtu: 1400",
		"target-exit-code: \"US\"",
		"target-exit-sn: \"sn-us\"",
		"target-nel: \"19.17.0\"",
		"target-route-ext: 0",
		"target-route-label: 19923216",
		"target-generation: 9",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("rendered proxy missing %q:\n%s", want, output)
		}
	}
}

func TestAppendUgreenConnectDataplaneYAML(t *testing.T) {
	builder := &strings.Builder{}
	err := appendUgreenConnectDataplaneYAML(builder, 9, "100.63.1.46/32", 1400, ncLink{
		RemoteIP: "61.145.124.80", RemotePort: 2288, TunnelID: 275, LinkID: 276,
	}, []accExitTarget{
		{Code: "US", SN: "sn-us", NEL: "19.17.0", RouteLabel: 19923216, Generation: 9, IsDefault: true},
		{Code: "HK", SN: "sn-hk", NEL: "19.13.0", RouteLabel: 19923152, Generation: 9},
	})
	if err != nil {
		t.Fatalf("append dataplane: %v", err)
	}
	output := builder.String()
	for _, want := range []string{
		"ugreenconnect-dataplane:",
		"  schema-version: 1",
		"  mode: flow_over_l3",
		"  generation: 9",
		"  required-exit-set:",
		"  vnet-ipv4: \"100.63.1.46/32\"",
		"    server: \"61.145.124.80\"",
		"    tunnel-id: 275",
		"    - code: \"US\"",
		"      route-label: 19923216",
		"      default: true",
		"    - code: \"HK\"",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("dataplane YAML missing %q:\n%s", want, output)
		}
	}
}

func TestAppendUgreenConnectDataplaneYAMLAllowsNonDefaultRequiredSubset(t *testing.T) {
	builder := &strings.Builder{}
	err := appendUgreenConnectDataplaneYAMLWithRequired(builder, 9, "100.63.1.46/32", 1400, ncLink{
		RemoteIP: "61.145.124.80", RemotePort: 2288, TunnelID: 275, LinkID: 276,
	}, []accExitTarget{
		{Code: "HK", SN: "sn-hk", NEL: "19.13.0", RouteLabel: 19923152, Generation: 9},
		{Code: "US", SN: "sn-us", NEL: "19.17.0", RouteLabel: 19923216, Generation: 9, IsDefault: true},
	}, []string{"HK"})
	if err != nil {
		t.Fatalf("append required subset: %v", err)
	}
	output := builder.String()
	if !strings.Contains(output, "    - \"HK\"\n") || strings.Contains(output, "    - \"US\"\n") {
		t.Fatalf("required-exit-set output =\n%s", output)
	}
}

func TestAppendUgreenConnectDataplaneYAMLAllowsDirectOnlyFlowProfile(t *testing.T) {
	builder := &strings.Builder{}
	if err := appendUgreenConnectDataplaneYAMLWithRequired(builder, 9, "100.63.1.46/32", 1400, ncLink{
		RemoteIP: "61.145.124.80", RemotePort: 2288, TunnelID: 275, LinkID: 276,
	}, nil, nil); err != nil {
		t.Fatalf("direct-only flow profile rejected: %v", err)
	}
	if !strings.Contains(builder.String(), "  required-exit-set:\n  vnet-ipv4:") || !strings.Contains(builder.String(), "  exits: []") {
		t.Fatalf("direct-only flow profile missing empty exit contract:\n%s", builder.String())
	}
}

func TestFlowRoutePendingIsDeferredCandidate(t *testing.T) {
	if !isRouteTableDeferredCandidate(&routePendingError{Reason: "flow_over_l3 exit HK sn=sn-hk unavailable: route not prewarmed"}) {
		t.Fatal("flow route pending was not classified as deferred")
	}
}

func TestRenderCoreConfigIncludesFlowL3DataplaneAndProxyTarget(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "conf.d"), 0o755); err != nil {
		t.Fatalf("mkdir conf.d: %v", err)
	}
	route40, ok := nelAddrToRouteLabel("19.17.0")
	if !ok {
		t.Fatal("derive route40")
	}
	now := time.Now()
	s := &supervisor{
		cfg: config{
			runtimeDir:           dir,
			homeDir:              dir,
			tunStack:             "mixed",
			glxDataPayloadMode:   "flow_over_l3",
			routeResolverTimeout: time.Second,
			ipSNCacheTTL:         time.Minute,
			snNELCacheTTL:        time.Minute,
		},
		registeredSerial: "client-sn",
	}
	acc := edgeAccConfigUpdate{
		Mode:      accModeFullTunnel,
		Direction: accDirectionOutbound,
		Groups: []edgeAccGroup{{
			Code: "US", Default: true, ExportList: []string{"exit-us"},
		}},
		VnetIP: &edgeVNetIPUpdate{VNetIP: "100.63.1.46"},
	}
	s.routeResolver = &routeResolver{
		s:         s,
		accConfig: acc,
		vnetConfig: edgeVNetIPUpdate{
			VNetIP: "100.63.1.46", ExportEdge: []edgeVNetIPExport{{Serial: "exit-us", Code: "US"}},
		},
		lastGoodRoutes: map[string]persistedACCRouteState{
			"exit-us": {
				RegisteredSerial: "client-sn", SN: "exit-us", NEL: "19.17.0", Route40: route40,
				RouteExt: uint8(route40 >> 32), RouteLabel: uint32(route40), RouteSource: "unit-test", UpdatedAt: now,
			},
		},
		snNELCache: make(map[string]snNELCacheEntry),
		accRouteStates: map[string]accRouteState{
			"exit-us": {
				Status: string(routeReadyOK), NEL: "19.17.0", Route40: route40,
				RouteExt: uint8(route40 >> 32), RouteLabel: uint32(route40), RouteSource: "unit-test", UpdatedAt: now,
			},
		},
	}
	payload := map[string]any{
		"Links": []any{map[string]any{
			"Name": "nc", "RemoteIp": "203.0.113.10", "RemotePort": 2288,
			"TunnelId": 275, "LinkId": 276, "RouteLabel": route40,
		}},
		"EdgeRoute": []any{map[string]any{"DestPrefix": "0.0.0.0/0", "RouteLabel": route40}},
		"EdgeRouteLabelFwdEntry": []any{map[string]any{
			"RouteLabel": route40, "IsDefault": true,
			"NexthopTunnels": []any{map[string]any{"TunnelId": 275}},
		}},
	}

	raw, err := s.renderCoreConfigYAMLFromPayload(payload, payload, "19.13.0")
	if err != nil {
		t.Fatalf("render flow-l3 config: %v", err)
	}
	output := string(raw)
	for _, want := range []string{
		"ugreenconnect-dataplane:",
		"  mode: flow_over_l3",
		"    glx-data-payload-mode: flow_over_l3",
		"    flow-l3-local-address: \"100.63.1.46/32\"",
		"    target-exit-code: \"US\"",
		"    target-nel: \"19.17.0\"",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("rendered config missing %q:\n%s", want, output)
		}
	}
	if !strings.Contains(output, "    target-route-label: "+strconv.FormatUint(uint64(uint32(route40)), 10)) {
		t.Fatalf("rendered config missing target route label:\n%s", output)
	}
	for _, forbidden := range []string{"white-dns-dynamic", "white-dns-bootstrap", "dynamic-pool-version"} {
		if strings.Contains(output, forbidden) {
			t.Fatalf("FlowL3 rendered legacy whiteDns pool marker %q:\n%s", forbidden, output)
		}
	}
}
