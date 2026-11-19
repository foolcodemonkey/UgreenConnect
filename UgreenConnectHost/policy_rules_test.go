package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"strings"
	"testing"
)

func TestExtractPolicyPackageFromTarGzBlackWhiteManifest(t *testing.T) {
	config := map[string]any{
		"groups": []any{
			map[string]any{
				"name":        "default",
				"whiteDomain": "white.txt",
				"blackDomain": "black.txt",
				"whiteDns":    "dns.txt",
				"whiteIp":     "white-ip.txt",
				"blackIp":     "black-ip.txt",
			},
		},
	}
	configBytes, err := json.Marshal(config)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}

	archiveBytes := mustBuildTestTarGz(t, map[string][]byte{
		"bundle/config.json":  configBytes,
		"bundle/white.txt":    []byte("safe.example.com\n*.trusted.example.com\n"),
		"bundle/black.txt":    []byte("bad.example.com\n"),
		"bundle/dns.txt":      []byte("1.1.1.1\n"),
		"bundle/white-ip.txt": []byte("10.0.0.0/8\n"),
		"bundle/black-ip.txt": []byte("203.0.113.9\n"),
	})

	payload, source, snapshot, err := extractPolicyPackageFromTarGz(archiveBytes, "BLACK_WHITE")
	if err != nil {
		t.Fatalf("extract policy package: %v", err)
	}
	if !strings.HasSuffix(source, "config.json") {
		t.Fatalf("source = %q, want config.json", source)
	}
	if snapshot.Selected != source {
		t.Fatalf("snapshot.Selected = %q, want %q", snapshot.Selected, source)
	}

	groups, ok := payload["groups"].([]any)
	if !ok || len(groups) != 1 {
		t.Fatalf("payload groups = %#v, want single group", payload["groups"])
	}
	group, ok := groups[0].(map[string]any)
	if !ok {
		t.Fatalf("group = %#v, want object", groups[0])
	}
	assertAnySliceContains(t, group["whiteDomainData"], "*.trusted.example.com", "safe.example.com")
	assertAnySliceContains(t, group["blackDomainData"], "bad.example.com")
	assertAnySliceContains(t, group["whiteDnsData"], "1.1.1.1")
	assertAnySliceContains(t, group["whiteIpData"], "10.0.0.0/8")
	assertAnySliceContains(t, group["blackIpData"], "203.0.113.9")
	if _, exists := payload["runtimePolicy"]; exists {
		t.Fatalf("group policy must retain exit scope instead of synthesizing global runtimePolicy: %#v", payload["runtimePolicy"])
	}

	rules := decodeBlackWhitePolicyRules(payload)
	if len(rules.DirectDomains)+len(rules.DirectCIDRs)+len(rules.ProxyDomains)+len(rules.ProxyCIDRs) != 0 {
		t.Fatalf("group policy leaked into global rules: %+v", rules)
	}
	for _, want := range []struct{ action, kind, value string }{
		{action: "deny", kind: "domain", value: "bad.example.com"},
		{action: "deny", kind: "cidr", value: "203.0.113.9/32"},
		{action: "proxy", kind: "domain", value: "safe.example.com"},
		{action: "proxy", kind: "domain-suffix", value: "trusted.example.com"},
		{action: "proxy", kind: "cidr", value: "10.0.0.0/8"},
	} {
		if !hasScopedPolicyRule(rules.ScopedRules, want.action, "exit:DEFAULT", want.kind, want.value) {
			t.Fatalf("scoped rule missing %+v in %+v", want, rules.ScopedRules)
		}
	}
}

func TestExtractPolicyPackageFromTarGzBlackWhiteV2EffectiveManifest(t *testing.T) {
	config := map[string]any{
		"schemaVersion": 2,
		"groups": []any{map[string]any{
			"code": "HK",
			"selection": map[string]any{
				"whiteDomainTags": []any{"google-new"},
			},
			"effective": map[string]any{
				"whiteDomainRef": "hk-white-domain-effective.txt",
			},
		}},
	}
	configBytes, err := json.Marshal(config)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	archiveBytes := mustBuildTestTarGz(t, map[string][]byte{
		"bundle/config.json":                   configBytes,
		"bundle/hk-white-domain-effective.txt": []byte("www.google.com\n"),
	})

	payload, source, _, err := extractPolicyPackageFromTarGz(archiveBytes, "BLACK_WHITE")
	if err != nil {
		t.Fatalf("extract policy package: %v", err)
	}
	if !strings.HasSuffix(source, "config.json") {
		t.Fatalf("source = %q, want config.json", source)
	}
	group := payload["groups"].([]any)[0].(map[string]any)
	if got := firstStringValue(group["whiteDomain"]); got != "hk-white-domain-effective.txt" {
		t.Fatalf("promoted effective ref = %q", got)
	}
	assertAnySliceContains(t, group["whiteDomainData"], "www.google.com")
}

func TestExtractPolicyPackageFromTarGzHostnameTextFallbackPreservesPatterns(t *testing.T) {
	archiveBytes := mustBuildTestTarGz(t, map[string][]byte{
		"scripts/install.lua": []byte(`
return {
  "*.service.example.com",
  "api.example.com",
  "*keyword*",
}
`),
	})

	payload, source, snapshot, err := extractPolicyPackageFromTarGz(archiveBytes, "HOSTNAME")
	if err != nil {
		t.Fatalf("extract policy package: %v", err)
	}
	if !strings.HasSuffix(source, "install.lua") {
		t.Fatalf("source = %q, want install.lua", source)
	}
	if snapshot.Selected != source {
		t.Fatalf("snapshot.Selected = %q, want %q", snapshot.Selected, source)
	}

	assertAnySliceContains(t, payload["domains"], "*.service.example.com", "api.example.com", "*keyword*")

	rules := decodeHostnamePolicyRules(payload)
	assertStringSliceContains(t, rules.ProxyDomains, "api.example.com")
	assertStringSliceContains(t, rules.ProxyDomainSuffixes, "service.example.com")
	assertStringSliceContains(t, rules.ProxyDomainKeywords, "keyword")
}

func TestDecodeIPGroupPolicyRules(t *testing.T) {
	payload := map[string]any{
		"groups": []any{
			map[string]any{
				"whiteIpData": []any{"10.0.0.0/8", "203.0.113.10"},
				"blackIpData": []any{"198.51.100.0/24", "198.51.100.7"},
			},
		},
	}

	rules := decodeIPGroupPolicyRules(payload)
	assertStringSliceContains(t, rules.ProxyCIDRs, "10.0.0.0/8", "203.0.113.10/32", "198.51.100.0/24", "198.51.100.7/32")
}

func TestDecodePortGroupPolicyRules(t *testing.T) {
	payload := map[string]any{
		"groups": []any{
			map[string]any{
				"whitePortData": []any{"53", 80},
				"blackPortData": []any{"443", json.Number("8443")},
			},
		},
	}

	rules := decodePortGroupPolicyRules(payload)
	assertStringSliceContains(t, rules.ProxyPorts, "53", "80", "443", "8443")
}

func TestAppendRuntimePolicyRulesWithDefaultProxyAction(t *testing.T) {
	var sb strings.Builder
	appendRuntimePolicyRulesWithProxy(&sb, runtimePolicyRules{
		DirectDomains: []string{"ads.example.com"},
		ProxyDomains:  []string{"api.example.com"},
		ProxyCIDRs:    []string{"8.8.8.8/32"},
	}, "PROXY_DEFAULT")

	got := sb.String()
	for _, want := range []string{
		"  - DOMAIN,ads.example.com,DIRECT\n",
		"  - DOMAIN,api.example.com,PROXY_DEFAULT\n",
		"  - IP-CIDR,8.8.8.8/32,PROXY_DEFAULT,no-resolve\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("rules output missing %q in:\n%s", want, got)
		}
	}
}

func mustBuildTestTarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()

	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for name, data := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: 0600,
			Size: int64(len(data)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header for %s: %v", name, err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatalf("write tar body for %s: %v", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar writer: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close gzip writer: %v", err)
	}
	return buf.Bytes()
}

func assertAnySliceContains(t *testing.T, value any, want ...string) {
	t.Helper()

	items, ok := value.([]any)
	if !ok {
		t.Fatalf("value = %#v, want []any", value)
	}
	got := make([]string, 0, len(items))
	for _, item := range items {
		s, ok := item.(string)
		if !ok {
			t.Fatalf("item = %#v, want string", item)
		}
		got = append(got, s)
	}
	assertStringSliceContains(t, got, want...)
}

func assertStringSliceContains(t *testing.T, got []string, want ...string) {
	t.Helper()

	for _, item := range want {
		if !stringSliceContains(got, item) {
			t.Fatalf("slice %v does not contain %q", got, item)
		}
	}
}

func stringSliceContains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}
