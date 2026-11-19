//go:build with_gvisor

package config

import (
	"testing"

	"github.com/metacubex/mihomo/adapter/outbound"
	C "github.com/metacubex/mihomo/constant"
)

func TestParseUgreenConnectDataplaneFlowL3Contract(t *testing.T) {
	raw := RawUgreenConnectDataplane{
		SchemaVersion: 1,
		Mode:          "flow_over_l3",
		Generation:    9,
		VNetIPv4:      "100.63.1.46/32",
		FlowL3: RawUgreenConnectFlowL3{
			Stack: "gvisor",
			MTU:   1400,
			TCP:   true,
			UDP:   true,
		},
		Transport: RawUgreenConnectTransport{
			Server: "61.145.124.80", Port: 2288, TunnelID: 275, LinkID: 276,
		},
		Exits: []RawUgreenConnectExit{
			{Code: "US", SN: "sn-us", NEL: "19.17.0", RouteLabel: 19923216, Default: true},
			{Code: "HK", SN: "sn-hk", NEL: "19.13.0", RouteLabel: 19923152},
		},
	}

	parsed, err := parseUgreenConnectDataplane(raw)
	if err != nil {
		t.Fatalf("parse dataplane: %v", err)
	}
	if parsed.Mode != "flow_over_l3" || parsed.Generation != 9 || parsed.FlowL3.MTU != 1400 {
		t.Fatalf("parsed dataplane = %+v", parsed)
	}
	if len(parsed.Exits) != 2 || parsed.Exits[0].Code != "US" || parsed.Exits[1].Code != "HK" {
		t.Fatalf("parsed exits = %+v", parsed.Exits)
	}
}

func TestParseUgreenConnectDataplaneRejectsAmbiguousExit(t *testing.T) {
	raw := RawUgreenConnectDataplane{
		SchemaVersion: 1,
		Mode:          "flow_over_l3",
		Generation:    9,
		VNetIPv4:      "100.63.1.46/32",
		FlowL3:        RawUgreenConnectFlowL3{Stack: "gvisor", MTU: 1400, TCP: true},
		Transport:     RawUgreenConnectTransport{Server: "61.145.124.80", Port: 2288, TunnelID: 275, LinkID: 276},
		Exits: []RawUgreenConnectExit{
			{Code: "US", SN: "sn-us-1", NEL: "19.17.0", RouteLabel: 19923216, Default: true},
			{Code: "US", SN: "sn-us-2", NEL: "19.18.0", RouteLabel: 19923217},
		},
	}
	if _, err := parseUgreenConnectDataplane(raw); err == nil {
		t.Fatal("duplicate exit code unexpectedly accepted")
	}
}

func TestParseUgreenConnectDataplaneRejectsUnknownRequiredExit(t *testing.T) {
	raw := RawUgreenConnectDataplane{
		SchemaVersion:   1,
		Mode:            "flow_over_l3",
		Generation:      9,
		RequiredExitSet: []string{"HK"},
		VNetIPv4:        "100.63.1.46/32",
		FlowL3:          RawUgreenConnectFlowL3{Stack: "gvisor", MTU: 1400, TCP: true},
		Transport:       RawUgreenConnectTransport{Server: "61.145.124.80", Port: 2288, TunnelID: 275, LinkID: 276},
		Exits: []RawUgreenConnectExit{{
			Code: "US", SN: "sn-us", NEL: "19.17.0", RouteLabel: 19923216, Default: true,
		}},
	}
	if _, err := parseUgreenConnectDataplane(raw); err == nil {
		t.Fatal("unknown required exit unexpectedly accepted")
	}
}

func TestParseUgreenConnectDataplaneAllowsRequiredNonDefaultExit(t *testing.T) {
	raw := RawUgreenConnectDataplane{
		SchemaVersion:   1,
		Mode:            "flow_over_l3",
		Generation:      9,
		RequiredExitSet: []string{"HK"},
		VNetIPv4:        "100.63.1.46/32",
		FlowL3:          RawUgreenConnectFlowL3{Stack: "gvisor", MTU: 1400, TCP: true},
		Transport:       RawUgreenConnectTransport{Server: "61.145.124.80", Port: 2288, TunnelID: 275, LinkID: 276},
		Exits: []RawUgreenConnectExit{{
			Code: "HK", SN: "sn-hk", NEL: "19.13.0", RouteLabel: 19923152,
		}},
	}
	parsed, err := parseUgreenConnectDataplane(raw)
	if err != nil {
		t.Fatalf("non-default required exit rejected: %v", err)
	}
	if len(parsed.RequiredExitCodes) != 1 || parsed.RequiredExitCodes[0] != "HK" {
		t.Fatalf("required exits = %v", parsed.RequiredExitCodes)
	}
}

func TestParseUgreenConnectDataplaneAllowsDirectOnlyFlowProfile(t *testing.T) {
	raw := RawUgreenConnectDataplane{
		SchemaVersion: 1,
		Mode:          "flow_over_l3",
		Generation:    9,
		VNetIPv4:      "100.63.1.46/32",
		FlowL3:        RawUgreenConnectFlowL3{Stack: "gvisor", MTU: 1400, TCP: true},
		Transport:     RawUgreenConnectTransport{Server: "61.145.124.80", Port: 2288, TunnelID: 275, LinkID: 276},
	}
	parsed, err := parseUgreenConnectDataplane(raw)
	if err != nil {
		t.Fatalf("direct-only flow profile rejected: %v", err)
	}
	if len(parsed.Exits) != 0 || len(parsed.RequiredExitCodes) != 0 {
		t.Fatalf("direct-only exits = %+v/%v", parsed.Exits, parsed.RequiredExitCodes)
	}
}

func TestParseFlowL3YAMLWithGLXProxy(t *testing.T) {
	raw := []byte(testFlowL3YAML)
	rawConfig, err := UnmarshalRawConfig(raw)
	if err != nil {
		t.Fatalf("unmarshal flow-l3 YAML: %v", err)
	}
	parsed, err := parseUgreenConnectDataplane(rawConfig.UgreenConnectDataplane)
	if err != nil {
		t.Fatalf("parse flow-l3 dataplane: %v", err)
	}
	if parsed == nil || parsed.Mode != "flow_over_l3" {
		t.Fatalf("dataplane = %+v", parsed)
	}
	if len(rawConfig.Proxy) != 1 {
		t.Fatalf("proxy mappings = %d, want 1", len(rawConfig.Proxy))
	}
	outbound.BeginPendingGLXConfig()
	defer outbound.AbortPendingGLXConfig()
	proxies, _, err := parseProxies(rawConfig)
	if err != nil {
		t.Fatalf("parse proxies: %v", err)
	}
	if err := validateUgreenConnectDataplaneProxies(parsed, proxies); err != nil {
		t.Fatalf("validate dataplane proxies: %v", err)
	}
	proxyAdapter := proxies["PROXY_US"].Adapter()
	if wrapper, wrapped := proxyAdapter.(interface{ Outbound() C.ProxyAdapter }); wrapped {
		proxyAdapter = wrapper.Outbound()
	}
	capability, ok := proxyAdapter.(flowl3ProxyCapability)
	if !ok || !capability.SupportsFlow() {
		t.Fatalf("PROXY_US capability = %T", proxyAdapter)
	}
}

func TestValidateUgreenConnectDataplaneProxiesRejectsGenerationMismatch(t *testing.T) {
	rawConfig, err := UnmarshalRawConfig([]byte(testFlowL3YAML))
	if err != nil {
		t.Fatalf("unmarshal flow-l3 YAML: %v", err)
	}
	rawConfig.Proxy[0]["target-generation"] = uint64(10)
	parsed, err := parseUgreenConnectDataplane(rawConfig.UgreenConnectDataplane)
	if err != nil {
		t.Fatalf("parse flow-l3 dataplane: %v", err)
	}
	outbound.BeginPendingGLXConfig()
	defer outbound.AbortPendingGLXConfig()
	proxies, _, err := parseProxies(rawConfig)
	if err != nil {
		t.Fatalf("parse proxies: %v", err)
	}
	if err := validateUgreenConnectDataplaneProxies(parsed, proxies); err == nil {
		t.Fatal("generation mismatch unexpectedly accepted")
	}
}

const testFlowL3YAML = `
mode: rule
ugreenconnect-dataplane:
  schema-version: 1
  mode: flow_over_l3
  generation: 9
  vnet-ipv4: 100.63.1.46/32
  flow-l3:
    stack: gvisor
    mtu: 1400
    tcp: true
    udp: true
    raw-ip-fallback: true
  transport:
    server: 61.145.124.80
    port: 2288
    tunnel-id: 275
    link-id: 276
  exits:
    - code: US
      sn: sn-us
      nel: 19.17.0
      route-ext: 0
      route-label: 19923216
      default: true
proxies:
  - name: PROXY_US
    type: glx
    server: 61.145.124.80
    port: 2288
    udp: true
    tunnel-id: 275
    link-id: 276
    route-ext: 0
    route-label: 19923216
    glx-data-payload-mode: flow_over_l3
    flow-l3-local-address: 100.63.1.46/32
    flow-l3-mtu: 1400
    target-exit-code: US
    target-exit-sn: sn-us
    target-nel: 19.17.0
    target-route-ext: 0
    target-route-label: 19923216
    target-generation: 9
    strict-target-routelabel: true
    raw-ip-routes:
      - cidr: 0.0.0.0/0
        route-ext: 0
        route-label: 19923216
rules:
  - MATCH,PROXY_US
`

type flowl3ProxyCapability interface {
	SupportsFlow() bool
}
