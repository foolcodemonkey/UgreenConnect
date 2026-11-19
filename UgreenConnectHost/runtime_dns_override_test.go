package main

import "testing"

func sameStringSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestExtractRuntimeDNSOverrideIgnoresServerConfigDNS(t *testing.T) {
	payload := map[string]any{
		"config": map[string]any{
			"masterDns":  "1.1.1.1",
			"standbyDns": "8.8.8.8",
		},
	}

	if override, ok := extractRuntimeDNSOverride(payload); ok {
		t.Fatalf("extractRuntimeDNSOverride returned override=%#v, want ignored server DNS", override)
	}
}

func TestBuildDataplaneSpecLockedForPayloadUsesSystemDNS(t *testing.T) {
	s := &supervisor{
		runtimeDNSOverride: runtimeDNSOverride{
			Master:  "4.4.4.4",
			Standby: "8.8.4.4",
			Source:  "test",
		},
	}
	payload := map[string]any{
		"config": map[string]any{
			"masterDns":  "1.1.1.1",
			"standbyDns": "8.8.8.8",
		},
	}

	spec := s.buildDataplaneSpecLockedForPayload(payload)
	servers := dataplaneUpstreamDNSServers(spec)
	want := defaultDataplaneUpstreamDNSServers()
	if !sameStringSlice(servers, want) {
		t.Fatalf("upstream servers = %v, want default/system dns %v", servers, want)
	}
}

func TestDataplaneTunIdentityHashTracksOnlyTunIdentity(t *testing.T) {
	spec := dataplaneSpec{
		RuntimeConfig: dataplaneRuntimeConfig{
			AccelerationReady: true,
			RouteTableReady:   true,
			LastNEL:           "22.53.0",
		},
		VpnSpec:       defaultAndroidVPNSpec(),
		TunAttachSpec: defaultAndroidTunAttachSpec(),
	}

	baseHash := dataplaneTunIdentityHash(spec)

	runtimeOnly := spec
	runtimeOnly.RuntimeConfig.LastNEL = "19.13.0"
	runtimeOnly.RuntimeConfig.AccelerationReady = false
	if got := dataplaneTunIdentityHash(runtimeOnly); got != baseHash {
		t.Fatalf("runtime-only hash = %s, want unchanged %s", got, baseHash)
	}

	tunChanged := spec
	tunChanged.VpnSpec.IPv4Address = "100.63.1.46"
	tunChanged.VpnSpec.IPv4PrefixLength = 32
	tunChanged.TunAttachSpec.Gateway = "100.63.1.46"
	if got := dataplaneTunIdentityHash(tunChanged); got == baseHash {
		t.Fatal("tun identity hash did not change after vpn/tun address changed")
	}
}

func TestComputeDataPlaneApplyKeyIgnoresRuntimeDNSOverride(t *testing.T) {
	links := map[string]any{
		"Links": []any{map[string]any{"RemoteIp": "1.2.3.4"}},
	}
	rules := runtimePolicyRules{
		ProxyDomains: []string{"example.com"},
	}

	key1 := computeDataPlaneApplyKey(links, nil, rules, runtimeDNSOverride{Master: "1.1.1.1", Standby: "8.8.8.8"}, "22.53.0")
	key2 := computeDataPlaneApplyKey(links, nil, rules, runtimeDNSOverride{Master: "9.9.9.9", Standby: "8.8.8.8"}, "22.53.0")
	if key1 != key2 {
		t.Fatal("computeDataPlaneApplyKey changed for ignored runtime DNS override")
	}
}

func TestExtractRuntimeDNSOverrideIgnoresEnvelopedBody(t *testing.T) {
	enveloped := `{"config":{"masterDns":"5.5.5.5","standbyDns":"6.6.6.6"},"method":"POST","serviceUrl":"http://127.0.0.1:8080/public/v1/action/UpdateConfig"}`
	payload := map[string]any{
		"body": enveloped,
	}

	if override, ok := extractRuntimeDNSOverride(payload); ok {
		t.Fatalf("extractRuntimeDNSOverride returned override=%#v for enveloped body, want ignored", override)
	}
}

func TestExtractRuntimeDNSOverrideIgnoresBlackWhiteRuntimePolicy(t *testing.T) {
	payload := map[string]any{
		"runtimePolicy": map[string]any{
			"whiteDns": []any{"8.8.8.8", "1.1.1.1"},
		},
	}

	if override, ok := extractRuntimeDNSOverride(payload); ok {
		t.Fatalf("extractRuntimeDNSOverride returned override=%#v for runtimePolicy whiteDns, want ignored", override)
	}
}

func TestExtractRuntimeDNSOverrideIgnoresBlackWhiteDefaultGroup(t *testing.T) {
	payload := map[string]any{
		"groups": []any{
			map[string]any{
				"default":      true,
				"whiteDnsData": []any{"9.9.9.9"},
			},
		},
	}

	if override, ok := extractRuntimeDNSOverride(payload); ok {
		t.Fatalf("extractRuntimeDNSOverride returned override=%#v for whiteDnsData, want ignored", override)
	}
}

func TestUnwrapPolicyEnvelope(t *testing.T) {
	content := map[string]any{
		"body":       `{"Tables":[{"Table":"AddrGroup","Items":[{"AddrGroupName":"AddrGroup_1","AddrGroupMembers":[{"IpAddrWithPrefix":"1.1.1.1/32"}]}]}]}`,
		"method":     "POST",
		"serviceUrl": "http://127.0.0.1:8080/public/v1/action/UpdateConfig",
	}

	unwrapped, source, ok := unwrapPolicyEnvelope(content)
	if !ok {
		t.Fatal("unwrapPolicyEnvelope returned ok=false, want true")
	}
	if source != "message.content.body.json" {
		t.Fatalf("source = %q, want message.content.body.json", source)
	}
	tables, _ := unwrapped["Tables"].([]any)
	if len(tables) != 1 {
		t.Fatalf("expected 1 table after unwrap, got %d", len(tables))
	}
}

func TestUnwrapPolicyEnvelopeNegative(t *testing.T) {
	if _, _, ok := unwrapPolicyEnvelope(map[string]any{"Tables": []any{}}); ok {
		t.Fatal("unwrapPolicyEnvelope unwrapped a non-envelope map, want false")
	}
	if _, _, ok := unwrapPolicyEnvelope(map[string]any{"body": "not-json"}); ok {
		t.Fatal("unwrapPolicyEnvelope unwrapped malformed body, want false")
	}
}

func TestFetchPolicyPayloadFromMessageUnwrapsEnvelopedBody(t *testing.T) {
	envelopedBody := `{"Tables":[{"Table":"AddrGroup","Items":[{"AddrGroupName":"AddrGroup_1","AddrGroupMembers":[{"IpAddrWithPrefix":"1.1.1.1/32"}]}]}]}`
	msg := map[string]any{
		"content": map[string]any{
			"body":       envelopedBody,
			"method":     "POST",
			"serviceUrl": "http://127.0.0.1:8080/public/v1/action/UpdateConfig",
		},
	}

	s := &supervisor{}
	payload, source, _, err := s.fetchPolicyPayloadFromMessage(msg, "IP_GROUP")
	if err != nil {
		t.Fatalf("fetchPolicyPayloadFromMessage returned err=%v", err)
	}
	if source != "message.content.body.json" {
		t.Fatalf("source = %q, want message.content.body.json", source)
	}
	tables, _ := payload["Tables"].([]any)
	if len(tables) != 1 {
		t.Fatalf("expected envelope body to be unwrapped, got payload=%v", payload)
	}
}

func TestIPGroupRulesDecodedFromEnvelopedBody(t *testing.T) {
	envelopedBody := `{"Tables":[{"Table":"AddrGroup","Items":[{"AddrGroupName":"AddrGroup_1","AddrGroupMembers":[{"IpAddrWithPrefix":"1.1.1.1/32"}]},{"AddrGroupName":"AddrGroup_2","AddrGroupMembers":[{"IpAddrWithPrefix":"2.2.2.2/32"}]}]}]}`
	msg := map[string]any{
		"content": map[string]any{
			"body":       envelopedBody,
			"method":     "POST",
			"serviceUrl": "http://127.0.0.1:8080/public/v1/action/UpdateConfig",
		},
	}

	s := &supervisor{}
	payload, _, _, err := s.fetchPolicyPayloadFromMessage(msg, "IP_GROUP")
	if err != nil {
		t.Fatalf("fetchPolicyPayloadFromMessage returned err=%v", err)
	}
	rules := decodeRuntimePolicyRulesByMessageType(payload, "IP_GROUP")
	if policyRuleCount(rules) == 0 {
		t.Fatalf("expected IP_GROUP rules to be decoded from enveloped body, got 0")
	}
}

func TestBuildConnectDNSFieldsSnapshotExplicitDNS(t *testing.T) {
	payload := map[string]any{
		"Links": []any{map[string]any{"RemoteIp": "1.2.3.4"}},
		"config": map[string]any{
			"masterDns":  "9.9.9.9",
			"standbyDns": "8.8.4.4",
		},
	}

	snapshot := buildConnectDNSFieldsSnapshot(payload)
	if usedDefault, _ := snapshot["usedDefault"].(bool); !usedDefault {
		t.Fatalf("usedDefault = false, want true because server DNS is ignored; snapshot=%v", snapshot)
	}
	if got, _ := snapshot["configMasterDns"].(string); got != "9.9.9.9" {
		t.Fatalf("configMasterDns = %q, want 9.9.9.9", got)
	}
	if got, _ := snapshot["configStandbyDns"].(string); got != "8.8.4.4" {
		t.Fatalf("configStandbyDns = %q, want 8.8.4.4", got)
	}
	servers, _ := snapshot["resolvedUpstreamDNSServers"].([]string)
	want := defaultDataplaneUpstreamDNSServers()
	if !sameStringSlice(servers, want) {
		t.Fatalf("resolvedUpstreamDNSServers = %v, want default/system dns %v", servers, want)
	}
}

func TestBuildConnectDNSFieldsSnapshotDefaultDNS(t *testing.T) {
	snapshot := buildConnectDNSFieldsSnapshot(map[string]any{
		"Links": []any{map[string]any{"RemoteIp": "1.2.3.4"}},
	})

	if usedDefault, _ := snapshot["usedDefault"].(bool); !usedDefault {
		t.Fatalf("usedDefault = false, want true; snapshot=%v", snapshot)
	}
	servers, _ := snapshot["resolvedUpstreamDNSServers"].([]string)
	want := defaultDataplaneUpstreamDNSServers()
	if !sameStringSlice(servers, want) {
		t.Fatalf("resolvedUpstreamDNSServers = %v, want default/system dns %v", servers, want)
	}
}
