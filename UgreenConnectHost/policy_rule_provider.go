package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type compiledPolicyRuleProvider struct {
	Name     string
	Behavior string
	Path     string
	Action   string
	Count    int
}

type compiledPolicyRuleProviderManifest struct {
	Providers []compiledPolicyRuleProvider
}

type compiledPolicyProviderStage struct {
	Name   string
	Action string
	Rules  runtimePolicyRules
}

func persistCompiledPolicyRuleProviders(runtimeDir string, compiled compiledAccelerationPolicy) (compiledPolicyRuleProviderManifest, error) {
	stages := compiledPolicyProviderStages(compiled)
	manifest := compiledPolicyRuleProviderManifest{}
	for index, stage := range stages {
		providers, err := persistPolicyProviderStage(runtimeDir, index, stage)
		if err != nil {
			return compiledPolicyRuleProviderManifest{}, err
		}
		manifest.Providers = append(manifest.Providers, providers...)
	}
	return manifest, nil
}

func compiledPolicyProviderStages(compiled compiledAccelerationPolicy) []compiledPolicyProviderStage {
	direct := mergeRuntimePolicyRules(
		directPolicyRulesOnly(compiled.GlobalRules),
		directPolicyRulesOnly(compiled.DenyOverrides),
	)
	stages := make([]compiledPolicyProviderStage, 0, len(compiled.Groups)+4)
	if !direct.empty() {
		stages = append(stages, compiledPolicyProviderStage{Name: "direct", Action: "DIRECT", Rules: direct})
	}

	dynamicByProxy := make(map[string]runtimePolicyRules)
	var dynamicOrder []string
	for _, rule := range compiled.DynamicWhiteRules {
		proxy := strings.TrimSpace(rule.Proxy)
		if proxy == "" {
			continue
		}
		if _, exists := dynamicByProxy[proxy]; !exists {
			dynamicOrder = append(dynamicOrder, proxy)
		}
		rules := dynamicByProxy[proxy]
		if domain := normalizeDomainValue(rule.Domain); domain != "" {
			rules.ProxyDomains = append(rules.ProxyDomains, domain)
		}
		if cidr := strings.TrimSpace(rule.CIDR); cidr != "" {
			rules.ProxyCIDRs = append(rules.ProxyCIDRs, cidr)
		}
		dynamicByProxy[proxy] = rules
	}
	for _, proxy := range dynamicOrder {
		stages = append(stages, compiledPolicyProviderStage{
			Name:   "dynamic-" + sanitizePolicyFilePart(proxy),
			Action: proxy,
			Rules:  proxyPolicyRulesOnly(dynamicByProxy[proxy]),
		})
	}

	for _, group := range compiled.Groups {
		rules := proxyPolicyRulesOnly(group.Rules)
		if rules.empty() {
			continue
		}
		stages = append(stages, compiledPolicyProviderStage{
			Name:   "group-" + sanitizePolicyFilePart(firstNonEmpty(group.Code, group.ProxyName)),
			Action: firstNonEmpty(strings.TrimSpace(group.ProxyName), defaultProxyGroupName),
			Rules:  rules,
		})
	}

	globalProxy := proxyPolicyRulesOnly(compiled.GlobalRules)
	if !globalProxy.empty() {
		stages = append(stages, compiledPolicyProviderStage{Name: "global-proxy", Action: defaultProxyGroupName, Rules: globalProxy})
	}
	return stages
}

func directPolicyRulesOnly(rules runtimePolicyRules) runtimePolicyRules {
	return runtimePolicyRules{
		DirectDomains:        rules.DirectDomains,
		DirectDomainSuffixes: rules.DirectDomainSuffixes,
		DirectDomainKeywords: rules.DirectDomainKeywords,
		DirectCIDRs:          rules.DirectCIDRs,
		DirectPorts:          rules.DirectPorts,
	}.normalized()
}

func proxyPolicyRulesOnly(rules runtimePolicyRules) runtimePolicyRules {
	return runtimePolicyRules{
		ProxyDomains:        rules.ProxyDomains,
		ProxyDomainSuffixes: rules.ProxyDomainSuffixes,
		ProxyDomainKeywords: rules.ProxyDomainKeywords,
		ProxyCIDRs:          rules.ProxyCIDRs,
		ProxyPorts:          rules.ProxyPorts,
	}.normalized()
}

func persistPolicyProviderStage(runtimeDir string, index int, stage compiledPolicyProviderStage) ([]compiledPolicyRuleProvider, error) {
	rules := stage.Rules.normalized()
	direct := strings.EqualFold(strings.TrimSpace(stage.Action), "DIRECT")
	domains := append([]string(nil), rules.ProxyDomains...)
	domainSuffixes := append([]string(nil), rules.ProxyDomainSuffixes...)
	cidrs := append([]string(nil), rules.ProxyCIDRs...)
	keywords := append([]string(nil), rules.ProxyDomainKeywords...)
	ports := append([]string(nil), rules.ProxyPorts...)
	if direct {
		domains = append([]string(nil), rules.DirectDomains...)
		domainSuffixes = append([]string(nil), rules.DirectDomainSuffixes...)
		cidrs = append([]string(nil), rules.DirectCIDRs...)
		keywords = append([]string(nil), rules.DirectDomainKeywords...)
		ports = append([]string(nil), rules.DirectPorts...)
	}

	domainPayload := append([]string(nil), domains...)
	for _, suffix := range domainSuffixes {
		domainPayload = append(domainPayload, "+."+normalizeDomainValue(suffix))
	}
	domainPayload = normalizeStringList(domainPayload)
	cidrs = normalizeStringList(cidrs)
	classical := make([]string, 0, len(keywords)+len(ports))
	for _, keyword := range normalizeStringList(keywords) {
		classical = append(classical, "DOMAIN-KEYWORD,"+keyword)
	}
	for _, port := range normalizeStringList(ports) {
		classical = append(classical, "DST-PORT,"+port)
	}

	stageName := fmt.Sprintf("%02d-%s", index, sanitizePolicyFilePart(stage.Name))
	var out []compiledPolicyRuleProvider
	for _, item := range []struct {
		behavior string
		values   []string
	}{
		{behavior: "domain", values: domainPayload},
		{behavior: "ipcidr", values: cidrs},
		{behavior: "classical", values: classical},
	} {
		if len(item.values) == 0 {
			continue
		}
		name := "sc-policy-" + stageName + "-" + item.behavior
		path, err := persistRuleProviderValues(runtimeDir, name, item.values)
		if err != nil {
			return nil, err
		}
		out = append(out, compiledPolicyRuleProvider{
			Name: name, Behavior: item.behavior, Path: path,
			Action: strings.TrimSpace(stage.Action), Count: len(item.values),
		})
	}
	return out, nil
}

func persistRuleProviderValues(runtimeDir, name string, values []string) (string, error) {
	runtimeDir = strings.TrimSpace(runtimeDir)
	if runtimeDir == "" {
		return "", fmt.Errorf("persist rule provider %s: runtime directory missing", name)
	}
	content := []byte(strings.Join(values, "\n") + "\n")
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	dir := filepath.Join(runtimeDir, "rule-providers")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create rule provider directory: %w", err)
	}
	path := filepath.Join(dir, sanitizePolicyFilePart(name)+"-"+digest[:16]+".txt")
	if current, err := os.ReadFile(path); err == nil && string(current) == string(content) {
		return path, nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, content, 0o644); err != nil {
		return "", fmt.Errorf("write rule provider %s: %w", name, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		if current, readErr := os.ReadFile(path); readErr != nil || string(current) != string(content) {
			return "", fmt.Errorf("publish rule provider %s: %w", name, err)
		}
	}
	return path, nil
}

func appendCompiledPolicyRuleProviderYAML(sb *strings.Builder, manifest compiledPolicyRuleProviderManifest) {
	if sb == nil || len(manifest.Providers) == 0 {
		return
	}
	sb.WriteString("rule-providers:\n")
	for _, provider := range manifest.Providers {
		sb.WriteString(fmt.Sprintf("  %s:\n", provider.Name))
		sb.WriteString("    type: file\n")
		sb.WriteString(fmt.Sprintf("    behavior: %s\n", provider.Behavior))
		sb.WriteString("    format: text\n")
		sb.WriteString(fmt.Sprintf("    path: %s\n", strconv.Quote(provider.Path)))
	}
}

func appendCompiledPolicyRuleSetRules(sb *strings.Builder, manifest compiledPolicyRuleProviderManifest) {
	if sb == nil {
		return
	}
	for _, provider := range manifest.Providers {
		suffix := ""
		if provider.Behavior == "ipcidr" {
			suffix = ",no-resolve"
		}
		sb.WriteString(fmt.Sprintf("  - RULE-SET,%s,%s%s\n", provider.Name, provider.Action, suffix))
	}
}
