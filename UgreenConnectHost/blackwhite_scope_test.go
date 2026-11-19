package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBlackWhiteArchiveDoesNotPromoteDefaultGroupToGlobal(t *testing.T) {
	archive := mustBuildTestTarGz(t, map[string][]byte{
		"config.json":         []byte(`{"groups":[{"code":"HK","blackIp":"777777-black-ip.txt"},{"code":"US","default":true,"whiteDomain":"us-white.txt"}]}`),
		"777777-black-ip.txt": []byte("203.0.113.7\n"),
		"us-white.txt":        []byte("www.google.com\n"),
	})
	payload, _, _, err := extractPolicyPackageFromTarGz(archive, "BLACK_WHITE")
	if err != nil {
		t.Fatalf("extract policy: %v", err)
	}
	if _, exists := payload["runtimePolicy"]; exists {
		t.Fatalf("group policy was promoted to global runtimePolicy: %#v", payload["runtimePolicy"])
	}
	rules := decodeBlackWhitePolicyRules(payload)
	if len(rules.DirectCIDRs) != 0 {
		t.Fatalf("HK exit-deny became global DIRECT: %+v", rules.DirectCIDRs)
	}
	if !hasScopedPolicyRule(rules.ScopedRules, "deny", "exit:HK", "cidr", "203.0.113.7/32") {
		t.Fatalf("scoped HK deny missing: %+v", rules.ScopedRules)
	}
}

func TestGlobalBlackRuleWinsOverWhiteRule(t *testing.T) {
	ctx := accRoutingContext{Mode: accModeTargeted, DefaultExit: defaultProxyGroupName}
	rules := runtimePolicyRules{
		DirectDomains: []string{"blocked.example.com"},
		ProxyDomains:  []string{"blocked.example.com"},
	}
	var sb strings.Builder
	appendAccelerationPolicyRules(&sb, ctx, rules, nil)
	assertRuleOrder(t, sb.String(),
		"DOMAIN,blocked.example.com,DIRECT",
		"DOMAIN,blocked.example.com,PROXY_DEFAULT",
	)
}

func TestNonDefaultHKDenyDoesNotOverrideUSOwnership(t *testing.T) {
	dir := writeScopedPolicyFiles(t, map[string]string{
		"hk-black.txt": "shared.example.com\n",
		"us-white.txt": "shared.example.com\n",
	})
	ctx := accRoutingContext{
		Mode: accModeTargeted,
		Groups: []accRoutingGroup{
			{Group: edgeAccGroup{Code: "HK", BlackDomain: "hk-black.txt"}, ProxyName: "PROXY_HK"},
			{Group: edgeAccGroup{Code: "US", WhiteDomain: "us-white.txt", Default: true}, ProxyName: "PROXY_US", IsDefault: true},
		},
	}
	resolve := func(name string) string { return filepath.Join(dir, name) }
	compiled := compileAccelerationPolicyRules(ctx, runtimePolicyRules{}, resolve)
	var sb strings.Builder
	appendCompiledAccelerationPolicyRules(&sb, compiled)
	if strings.Contains(sb.String(), "DOMAIN,shared.example.com,DIRECT") {
		t.Fatalf("non-default HK deny incorrectly became global DIRECT:\n%s", sb.String())
	}
	if !strings.Contains(sb.String(), "DOMAIN,shared.example.com,PROXY_US") {
		t.Fatalf("US ownership missing:\n%s", sb.String())
	}
	status := findPolicyRenderStatus(compiled.Statuses, "hk-black.txt", "exit:HK")
	if status == nil || status.Rendered != 0 || !strings.Contains(status.RenderReason, "owned-by-US") {
		t.Fatalf("HK deny status = %+v", status)
	}
}

func TestNonDefaultHKDenyWithoutOwnershipHasExplicitNoRenderReason(t *testing.T) {
	dir := writeScopedPolicyFiles(t, map[string]string{"777777-black-ip.txt": "203.0.113.7\n"})
	ctx := accRoutingContext{
		Mode: accModeFull,
		Groups: []accRoutingGroup{
			{Group: edgeAccGroup{Code: "HK", BlackIP: "777777-black-ip.txt"}, ProxyName: "PROXY_HK"},
			{Group: edgeAccGroup{Code: "US", Default: true}, ProxyName: "PROXY_US", IsDefault: true},
		},
	}
	compiled := compileAccelerationPolicyRules(ctx, runtimePolicyRules{}, func(name string) string { return filepath.Join(dir, name) })
	var sb strings.Builder
	appendCompiledAccelerationPolicyRules(&sb, compiled)
	if strings.Contains(sb.String(), "203.0.113.7/32,DIRECT") {
		t.Fatalf("non-default HK deny unexpectedly rendered:\n%s", sb.String())
	}
	status := findPolicyRenderStatus(compiled.Statuses, "777777-black-ip.txt", "exit:HK")
	if status == nil || status.Rendered != 0 || !strings.Contains(status.RenderReason, "default-exit-is-US") {
		t.Fatalf("scope status = %+v", status)
	}
}

func TestHKDenyBecomesDirectOverrideWhenHKIsDefault(t *testing.T) {
	dir := writeScopedPolicyFiles(t, map[string]string{"hk-black.txt": "blocked.example.com\n"})
	ctx := accRoutingContext{
		Mode: accModeFull,
		Groups: []accRoutingGroup{
			{Group: edgeAccGroup{Code: "HK", BlackDomain: "hk-black.txt", Default: true}, ProxyName: "PROXY_HK", IsDefault: true},
			{Group: edgeAccGroup{Code: "US"}, ProxyName: "PROXY_US"},
		},
	}
	compiled := compileAccelerationPolicyRules(ctx, runtimePolicyRules{}, func(name string) string { return filepath.Join(dir, name) })
	var sb strings.Builder
	appendCompiledAccelerationPolicyRules(&sb, compiled)
	if !strings.Contains(sb.String(), "DOMAIN,blocked.example.com,DIRECT") {
		t.Fatalf("default HK deny override missing:\n%s", sb.String())
	}
	status := findPolicyRenderStatus(compiled.Statuses, "hk-black.txt", "exit:HK")
	if status == nil || status.Rendered != 1 || status.RenderReason != "default-exit-deny-direct-override" {
		t.Fatalf("HK default deny status = %+v", status)
	}
}

func TestExplicitGlobalGroupBlackAlwaysRendersDirect(t *testing.T) {
	dir := writeScopedPolicyFiles(t, map[string]string{"global-black.txt": "203.0.113.9\n"})
	ctx := accRoutingContext{
		Mode: accModeTargeted,
		Groups: []accRoutingGroup{
			{Group: edgeAccGroup{Code: "HK", BlackIP: "global-black.txt", BlackIPScope: "global"}, ProxyName: "PROXY_HK"},
			{Group: edgeAccGroup{Code: "US", Default: true}, ProxyName: "PROXY_US", IsDefault: true},
		},
	}
	compiled := compileAccelerationPolicyRules(ctx, runtimePolicyRules{}, func(name string) string { return filepath.Join(dir, name) })
	var sb strings.Builder
	appendCompiledAccelerationPolicyRules(&sb, compiled)
	if !strings.Contains(sb.String(), "IP-CIDR,203.0.113.9/32,DIRECT,no-resolve") {
		t.Fatalf("explicit global black rule missing:\n%s", sb.String())
	}
	status := findPolicyRenderStatus(compiled.Statuses, "global-black.txt", "global")
	if status == nil || status.Rendered != 1 || status.RenderReason != "global-direct-priority" {
		t.Fatalf("global source status = %+v", status)
	}
}

func TestMode0IgnoresBusinessPoliciesBeforeReadingGroupFiles(t *testing.T) {
	resolveCalls := 0
	ctx := accRoutingContext{
		Mode: accModeFullTunnel,
		Groups: []accRoutingGroup{{
			Group: edgeAccGroup{
				Code:        "US",
				Default:     true,
				WhiteDomain: "us-white-domain.txt",
				BlackDomain: "us-black-domain.txt",
			},
			ProxyName: "PROXY_US",
			IsDefault: true,
		}},
	}
	rules := runtimePolicyRules{
		DirectDomains: []string{"runtime-direct.example"},
		ProxyDomains:  []string{"runtime-proxy.example"},
		PolicySources: []policyRuleSourceStatus{{
			Source: "ip-group-cache",
			Scope:  "global",
			Action: "deny",
			Loaded: 1,
		}},
	}

	compiled := compileAccelerationPolicyRules(ctx, rules, func(name string) string {
		resolveCalls++
		return name
	})

	if resolveCalls != 0 {
		t.Fatalf("Mode 0 resolved %d business policy files, want 0", resolveCalls)
	}
	if compiled.Err != nil {
		t.Fatalf("Mode 0 business policy compilation returned error: %v", compiled.Err)
	}
	var sb strings.Builder
	appendCompiledAccelerationPolicyRules(&sb, compiled)
	if got := sb.String(); got != "" {
		t.Fatalf("Mode 0 compiled business rules = %q, want empty", got)
	}
	for _, source := range []string{"ip-group-cache", "us-black-domain.txt", "us-white-domain.txt"} {
		status := findPolicyRenderStatusBySource(compiled.Statuses, source)
		if status == nil || status.Rendered != 0 || status.Effective != 0 || status.RenderReason != "mode-0-ignored" {
			t.Fatalf("Mode 0 ignored status for %q = %+v", source, status)
		}
	}
}

func writeScopedPolicyFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return dir
}

func findPolicyRenderStatus(statuses []policyRuleSourceStatus, source, scope string) *policyRuleSourceStatus {
	for i := range statuses {
		if statuses[i].Source == source && statuses[i].Scope == scope {
			return &statuses[i]
		}
	}
	return nil
}

func findPolicyRenderStatusBySource(statuses []policyRuleSourceStatus, source string) *policyRuleSourceStatus {
	for i := range statuses {
		if statuses[i].Source == source {
			return &statuses[i]
		}
	}
	return nil
}
