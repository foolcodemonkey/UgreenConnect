package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestPersistCompiledPolicyRuleProvidersKeepsMainYAMLSmall(t *testing.T) {
	compiled := compiledAccelerationPolicy{
		GlobalRules: runtimePolicyRules{},
		Groups: []compiledACCGroupPolicy{{
			Code:      "HK",
			ProxyName: "PROXY_HK",
		}},
	}
	for i := 0; i < 1500; i++ {
		compiled.DenyOverrides.DirectDomains = append(compiled.DenyOverrides.DirectDomains, fmt.Sprintf("direct-%04d.example", i))
	}
	for i := 0; i < 1800; i++ {
		compiled.Groups[0].Rules.ProxyDomains = append(compiled.Groups[0].Rules.ProxyDomains, fmt.Sprintf("proxy-%04d.example", i))
	}
	compiled.Groups[0].Rules.ProxyCIDRs = []string{"192.0.2.0/24", "2001:db8::/32"}

	manifest, err := persistCompiledPolicyRuleProviders(t.TempDir(), compiled)
	if err != nil {
		t.Fatalf("persist providers: %v", err)
	}
	if len(manifest.Providers) != 3 {
		t.Fatalf("provider count = %d, want 3: %+v", len(manifest.Providers), manifest.Providers)
	}

	var definitions strings.Builder
	appendCompiledPolicyRuleProviderYAML(&definitions, manifest)
	var rules strings.Builder
	appendCompiledPolicyRuleSetRules(&rules, manifest)
	mainYAML := definitions.String() + "rules:\n" + rules.String()
	if strings.Contains(mainYAML, "direct-0000.example") || strings.Contains(mainYAML, "proxy-0000.example") {
		t.Fatalf("main YAML contains flattened policy entries:\n%s", mainYAML)
	}
	if got := strings.Count(rules.String(), "RULE-SET,"); got != 3 {
		t.Fatalf("RULE-SET count = %d, want 3:\n%s", got, rules.String())
	}
	if len(mainYAML) > 4096 {
		t.Fatalf("main policy YAML too large: %d bytes", len(mainYAML))
	}

	counts := map[string]int{}
	for _, provider := range manifest.Providers {
		raw, readErr := os.ReadFile(provider.Path)
		if readErr != nil {
			t.Fatalf("read provider %s: %v", provider.Name, readErr)
		}
		counts[provider.Behavior] += len(strings.Fields(string(raw)))
	}
	if counts["domain"] != 3300 {
		t.Fatalf("domain provider entries = %d, want 3300", counts["domain"])
	}
	if counts["ipcidr"] != 2 {
		t.Fatalf("ipcidr provider entries = %d, want 2", counts["ipcidr"])
	}
}

func TestPersistCompiledPolicyRuleProvidersPreservesKeywordsAndPorts(t *testing.T) {
	compiled := compiledAccelerationPolicy{
		Groups: []compiledACCGroupPolicy{{
			Code:      "US",
			ProxyName: "PROXY_US",
			Rules: runtimePolicyRules{
				ProxyDomainKeywords: []string{"google"},
				ProxyPorts:          []string{"443"},
			},
		}},
	}
	manifest, err := persistCompiledPolicyRuleProviders(t.TempDir(), compiled)
	if err != nil {
		t.Fatalf("persist providers: %v", err)
	}
	if len(manifest.Providers) != 1 || manifest.Providers[0].Behavior != "classical" {
		t.Fatalf("providers = %+v, want one classical provider", manifest.Providers)
	}
	raw, err := os.ReadFile(manifest.Providers[0].Path)
	if err != nil {
		t.Fatalf("read provider: %v", err)
	}
	for _, want := range []string{"DOMAIN-KEYWORD,google", "DST-PORT,443"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("provider missing %q:\n%s", want, raw)
		}
	}
}
