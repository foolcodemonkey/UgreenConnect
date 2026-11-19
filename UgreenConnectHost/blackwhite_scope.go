package main

import (
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"time"
)

type compiledACCGroupPolicy struct {
	Code      string
	ProxyName string
	Rules     runtimePolicyRules
}

func (s *supervisor) writeBlackWhitePolicyStatus(ctx accRoutingContext, compiled compiledAccelerationPolicy) {
	if s == nil {
		return
	}
	payload := map[string]any{
		"updatedAt": time.Now().UTC().Format(time.RFC3339),
		"mode":      ctx.Mode, "direction": ctx.Direction,
		"defaultExitCode": defaultACCRoutingGroupCode(ctx.Groups),
		"sources":         compiled.Statuses,
	}
	if ctx.Mode == accModeFullTunnel {
		payload["ignored"] = true
		payload["renderReason"] = mode0PolicyRenderReason
	}
	if compiled.Err != nil {
		payload["error"] = compiled.Err.Error()
	}
	s.writeJSONSnapshot("blackwhite-policy-normalized.json", payload)
}

type compiledAccelerationPolicy struct {
	GlobalRules       runtimePolicyRules
	DenyOverrides     runtimePolicyRules
	DynamicWhiteRules []accResolvedWhiteDomainRule
	Groups            []compiledACCGroupPolicy
	Statuses          []policyRuleSourceStatus
	Err               error
}

const mode0PolicyRenderReason = "mode-0-ignored"

func mode0IgnoredAccelerationPolicy(ctx accRoutingContext, runtimeRules runtimePolicyRules) compiledAccelerationPolicy {
	statuses := make([]policyRuleSourceStatus, 0, len(runtimeRules.PolicySources)+len(ctx.Groups)*6)
	for _, status := range runtimeRules.PolicySources {
		if strings.TrimSpace(status.Scope) == "" {
			status.Scope = normalizePolicyScope("", status.GroupCode)
			if status.Scope == "" {
				status.Scope = "global"
			}
		}
		if strings.TrimSpace(status.Action) == "" {
			status.Action = "policy"
		}
		status.Effective = 0
		status.Rendered = 0
		status.RenderReason = mode0PolicyRenderReason
		statuses = append(statuses, status)
	}
	appendGroupSource := func(source, scope, action, groupCode string) {
		source = strings.TrimSpace(source)
		if source == "" {
			return
		}
		scope = normalizePolicyScope(scope, groupCode)
		if scope == "" {
			scope = "global"
		}
		statuses = append(statuses, policyRuleSourceStatus{
			Source:       source,
			Scope:        scope,
			Action:       action,
			GroupCode:    normalizeExitCode(groupCode),
			RenderReason: mode0PolicyRenderReason,
		})
	}
	for _, routingGroup := range ctx.Groups {
		group := routingGroup.Group
		code := normalizeExitCode(group.Code)
		appendGroupSource(group.WhiteDomain, "", "proxy", code)
		appendGroupSource(group.WhiteIP, "", "proxy", code)
		appendGroupSource(group.WhitePort, "", "proxy", code)
		appendGroupSource(group.BlackDomain, firstNonEmpty(group.BlackDomainScope, group.Scope), "deny", code)
		appendGroupSource(group.BlackIP, firstNonEmpty(group.BlackIPScope, group.Scope), "deny", code)
		appendGroupSource(group.BlackPort, firstNonEmpty(group.BlackPortScope, group.Scope), "deny", code)
	}

	return compiledAccelerationPolicy{Statuses: normalizePolicySourceStatuses(statuses)}
}

func compileAccelerationPolicyRules(ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string) compiledAccelerationPolicy {
	if ctx.Mode == accModeFullTunnel {
		return mode0IgnoredAccelerationPolicy(ctx, runtimeRules)
	}
	runtimeRules = runtimeRules.normalized()
	compiled := compiledAccelerationPolicy{GlobalRules: runtimeRules}
	defaultCode := defaultACCRoutingGroupCode(ctx.Groups)

	whiteByCode := make(map[string]runtimePolicyRules, len(ctx.Groups))
	denyByCode := make(map[string][]normalizedPolicyRule, len(ctx.Groups))
	allScoped := append([]normalizedPolicyRule(nil), runtimeRules.ScopedRules...)
	statuses := append([]policyRuleSourceStatus(nil), runtimeRules.PolicySources...)
	for _, group := range ctx.Groups {
		code := normalizeExitCode(group.Group.Code)
		whiteByCode[code] = decodeACCGroupPolicyRules(group.Group, resolveFile)
		_, denyRules, denyStatuses := decodeACCGroupDenyPolicyRules(group.Group, resolveFile)
		allScoped = append(allScoped, denyRules...)
		statuses = append(statuses, denyStatuses...)
	}
	allScoped = normalizeScopedPolicyRules(allScoped)
	statuses = normalizePolicySourceStatuses(statuses)
	for _, rule := range allScoped {
		if rule.Scope == "global" {
			appendNormalizedGlobalPolicyRule(&compiled.GlobalRules, rule)
			continue
		}
		if rule.Action != "deny" || !strings.HasPrefix(rule.Scope, "exit:") {
			continue
		}
		code := normalizeExitCode(strings.TrimPrefix(rule.Scope, "exit:"))
		denyByCode[code] = append(denyByCode[code], rule)
	}

	originalWhiteByCode := make(map[string]runtimePolicyRules, len(whiteByCode))
	for code, rules := range whiteByCode {
		originalWhiteByCode[code] = rules
		whiteByCode[code] = filterProxyRulesByDenies(rules, denyByCode[code])
	}
	compiled.DynamicWhiteRules = filterDynamicWhiteRulesByDenies(ctx.DynamicWhiteDomainRules, ctx.Groups, denyByCode)
	for _, group := range ctx.Groups {
		code := normalizeExitCode(group.Group.Code)
		compiled.Groups = append(compiled.Groups, compiledACCGroupPolicy{
			Code: code, ProxyName: group.ProxyName, Rules: whiteByCode[code],
		})
	}

	for code, denies := range denyByCode {
		for _, deny := range denies {
			owner := findOtherACCPolicyOwner(code, deny, whiteByCode, compiled.DynamicWhiteRules, ctx.Groups)
			if code == defaultCode && owner == "" {
				appendNormalizedDirectRule(&compiled.DenyOverrides, deny)
			}
		}
	}
	compiled.DenyOverrides = compiled.DenyOverrides.normalized()
	compiled.Statuses = compilePolicySourceStatuses(statuses, allScoped, originalWhiteByCode, whiteByCode, compiled.DynamicWhiteRules, ctx.Groups, defaultCode, ctx.Mode)
	return compiled
}

func (s *supervisor) appendAccelerationBusinessPolicyRules(sb *strings.Builder, ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string) error {
	if ctx.Mode == accModeFullTunnel {
		s.writeBlackWhitePolicyStatus(ctx, mode0IgnoredAccelerationPolicy(ctx, runtimeRules))
		return nil
	}
	compiled := compileAccelerationPolicyRules(ctx, runtimeRules, resolveFile)
	s.writeBlackWhitePolicyStatus(ctx, compiled)
	if compiled.Err != nil {
		return compiled.Err
	}
	appendCompiledAccelerationPolicyRules(sb, compiled)
	return nil
}

func appendCompiledAccelerationPolicyRules(sb *strings.Builder, compiled compiledAccelerationPolicy) {
	appendDirectPolicyRules(sb, compiled.GlobalRules)
	appendDirectPolicyRules(sb, compiled.DenyOverrides)
	appendACCResolvedWhiteDomainPolicyRules(sb, compiled.DynamicWhiteRules)
	for _, group := range compiled.Groups {
		appendProxyPolicyRulesWithProxy(sb, group.Rules, group.ProxyName)
	}
	appendProxyPolicyRulesWithProxy(sb, compiled.GlobalRules, defaultProxyGroupName)
}

func defaultACCRoutingGroupCode(groups []accRoutingGroup) string {
	for _, group := range groups {
		if group.IsDefault {
			return normalizeExitCode(group.Group.Code)
		}
	}
	if len(groups) > 0 {
		return normalizeExitCode(groups[0].Group.Code)
	}
	return ""
}

// requiredACCExitCodes describes the logical exits that the final policy can
// actually select for a generation. It is intentionally computed before Flow
// proxy YAML is rendered so Host can prewarm those exits as one barrier.
func requiredACCExitCodes(ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string, bypasses ...controlPlaneBypassTargets) []string {
	byProxy := make(map[string]string, len(ctx.Groups))
	for _, group := range ctx.Groups {
		byProxy[strings.TrimSpace(group.ProxyName)] = normalizeExitCode(group.Group.Code)
	}
	selected := make(map[string]struct{}, len(ctx.ExitTargets))
	addCode := func(code string) {
		code = normalizeExitCode(code)
		if code != "" && code != "UNKNOWN" {
			selected[code] = struct{}{}
		}
	}
	addProxy := func(proxy string) {
		addCode(byProxy[strings.TrimSpace(proxy)])
	}
	addDefault := func() {
		addCode(defaultACCRoutingGroupCode(ctx.Groups))
	}

	// Mode 0 and Mode 1/Direction tails have a GLX default route even when
	// there are no explicit white-list rules. Mode 2 only adds exits selected
	// by explicit policy or dynamic white-domain ownership.
	if ctx.Mode == accModeFullTunnel || ctx.Mode == accModeFull {
		addDefault()
	}
	if ctx.Mode != accModeFullTunnel {
		compiled := compileAccelerationPolicyRules(ctx, runtimeRules, resolveFile)
		for _, group := range compiled.Groups {
			if proxyPolicyRuleCount(group.Rules) > 0 {
				addCode(group.Code)
			}
		}
		if proxyPolicyRuleCount(compiled.GlobalRules) > 0 {
			addDefault()
		}
		for _, rule := range compiled.DynamicWhiteRules {
			addProxy(rule.Proxy)
		}
		for _, policy := range buildACCWhiteDNSNameserverPolicies(ctx, runtimeRules, resolveFile, bypasses...) {
			addProxy(policy.Proxy)
		}
		// Candidates include retained and newly discovered whiteDns ownership;
		// include them before the asynchronous resolver runs so a late answer
		// cannot introduce an unprepared exit into the submitted YAML.
		for _, candidate := range buildACCWhiteDomainCandidates(ctx, runtimeRules, resolveFile, bypasses...) {
			addCode(candidate.ExitCode)
			addProxy(candidate.Proxy)
		}
	}
	for _, rule := range ctx.DynamicWhiteDomainRules {
		addCode(rule.ExitCode)
		addProxy(rule.Proxy)
	}

	// Keep output stable in the same order as the ACC catalog, then include any
	// policy code that was not present in the catalog so the renderer can fail
	// with an explicit unknown-exit error.
	out := make([]string, 0, len(selected))
	emitted := make(map[string]struct{}, len(selected))
	for _, target := range ctx.ExitTargets {
		code := normalizeExitCode(target.Code)
		if _, ok := selected[code]; ok {
			out = append(out, code)
			emitted[code] = struct{}{}
		}
	}
	var rest []string
	for code := range selected {
		if _, ok := emitted[code]; !ok {
			rest = append(rest, code)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}

func proxyPolicyRuleCount(rules runtimePolicyRules) int {
	rules = rules.normalized()
	return len(rules.ProxyDomains) +
		len(rules.ProxyDomainSuffixes) +
		len(rules.ProxyDomainKeywords) +
		len(rules.ProxyCIDRs) +
		len(rules.ProxyPorts)
}

func filterProxyRulesByDenies(rules runtimePolicyRules, denies []normalizedPolicyRule) runtimePolicyRules {
	if len(denies) == 0 {
		return rules.normalized()
	}
	var out runtimePolicyRules
	for _, rule := range runtimeProxyRulesAsNormalized(rules) {
		if anyDenyMatchesWhiteRule(denies, rule) {
			continue
		}
		appendNormalizedProxyRule(&out, rule)
	}
	return out.normalized()
}

func filterDynamicWhiteRulesByDenies(rules []accResolvedWhiteDomainRule, groups []accRoutingGroup, denyByCode map[string][]normalizedPolicyRule) []accResolvedWhiteDomainRule {
	codeByProxy := make(map[string]string, len(groups))
	for _, group := range groups {
		codeByProxy[group.ProxyName] = normalizeExitCode(group.Group.Code)
	}
	out := make([]accResolvedWhiteDomainRule, 0, len(rules))
	for _, rule := range rules {
		code := codeByProxy[rule.Proxy]
		domainRule := normalizedPolicyRule{Action: "proxy", Kind: "domain", Value: normalizeDomainValue(rule.Domain)}
		cidrRule := normalizedPolicyRule{Action: "proxy", Kind: "cidr", Value: strings.TrimSpace(rule.CIDR)}
		if anyDenyMatchesWhiteRule(denyByCode[code], domainRule) || anyDenyMatchesWhiteRule(denyByCode[code], cidrRule) {
			continue
		}
		out = append(out, rule)
	}
	return out
}

func runtimeProxyRulesAsNormalized(rules runtimePolicyRules) []normalizedPolicyRule {
	rules = rules.normalized()
	out := make([]normalizedPolicyRule, 0, policyRuleCount(rules))
	for _, value := range rules.ProxyDomains {
		out = append(out, normalizedPolicyRule{Action: "proxy", Kind: "domain", Value: value})
	}
	for _, value := range rules.ProxyDomainSuffixes {
		out = append(out, normalizedPolicyRule{Action: "proxy", Kind: "domain-suffix", Value: value})
	}
	for _, value := range rules.ProxyDomainKeywords {
		out = append(out, normalizedPolicyRule{Action: "proxy", Kind: "domain-keyword", Value: value})
	}
	for _, value := range rules.ProxyCIDRs {
		out = append(out, normalizedPolicyRule{Action: "proxy", Kind: "cidr", Value: value})
	}
	for _, value := range rules.ProxyPorts {
		out = append(out, normalizedPolicyRule{Action: "proxy", Kind: "port", Value: value})
	}
	return out
}

func appendNormalizedProxyRule(out *runtimePolicyRules, rule normalizedPolicyRule) {
	if out == nil {
		return
	}
	switch rule.Kind {
	case "domain":
		out.ProxyDomains = append(out.ProxyDomains, rule.Value)
	case "domain-suffix":
		out.ProxyDomainSuffixes = append(out.ProxyDomainSuffixes, rule.Value)
	case "domain-keyword":
		out.ProxyDomainKeywords = append(out.ProxyDomainKeywords, rule.Value)
	case "cidr":
		out.ProxyCIDRs = append(out.ProxyCIDRs, rule.Value)
	case "port":
		out.ProxyPorts = append(out.ProxyPorts, rule.Value)
	}
}

func anyDenyMatchesWhiteRule(denies []normalizedPolicyRule, white normalizedPolicyRule) bool {
	for _, deny := range denies {
		if denyMatchesWhiteRule(deny, white) {
			return true
		}
	}
	return false
}

func denyMatchesWhiteRule(deny, white normalizedPolicyRule) bool {
	if deny.Kind == "domain" {
		return white.Kind == "domain" && normalizeDomainValue(deny.Value) == normalizeDomainValue(white.Value)
	}
	if deny.Kind == "domain-suffix" {
		suffix := normalizeDomainValue(deny.Value)
		value := normalizeDomainValue(white.Value)
		return (white.Kind == "domain" || white.Kind == "domain-suffix") && (value == suffix || strings.HasSuffix(value, "."+suffix))
	}
	if deny.Kind == "domain-keyword" {
		return white.Kind == "domain-keyword" && strings.EqualFold(deny.Value, white.Value)
	}
	if deny.Kind == "port" {
		return white.Kind == "port" && strings.TrimSpace(deny.Value) == strings.TrimSpace(white.Value)
	}
	if deny.Kind != "cidr" || white.Kind != "cidr" {
		return false
	}
	denyPrefix, denyErr := netip.ParsePrefix(deny.Value)
	whitePrefix, whiteErr := netip.ParsePrefix(white.Value)
	if denyErr != nil || whiteErr != nil {
		return false
	}
	return denyPrefix.Contains(whitePrefix.Addr()) && denyPrefix.Bits() <= whitePrefix.Bits()
}

func findOtherACCPolicyOwner(deniedCode string, deny normalizedPolicyRule, whiteByCode map[string]runtimePolicyRules, dynamic []accResolvedWhiteDomainRule, groups []accRoutingGroup) string {
	codes := make([]string, 0, len(whiteByCode))
	for code := range whiteByCode {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	for _, code := range codes {
		if code == deniedCode {
			continue
		}
		for _, white := range runtimeProxyRulesAsNormalized(whiteByCode[code]) {
			if denyMatchesWhiteRule(deny, white) {
				return code
			}
		}
	}
	codeByProxy := make(map[string]string, len(groups))
	for _, group := range groups {
		codeByProxy[group.ProxyName] = normalizeExitCode(group.Group.Code)
	}
	for _, rule := range dynamic {
		code := codeByProxy[rule.Proxy]
		if code == deniedCode {
			continue
		}
		for _, white := range []normalizedPolicyRule{
			{Kind: "domain", Value: rule.Domain},
			{Kind: "cidr", Value: rule.CIDR},
		} {
			if denyMatchesWhiteRule(deny, white) {
				return code
			}
		}
	}
	return ""
}

func compilePolicySourceStatuses(
	statuses []policyRuleSourceStatus,
	rules []normalizedPolicyRule,
	originalWhiteByCode map[string]runtimePolicyRules,
	whiteByCode map[string]runtimePolicyRules,
	dynamic []accResolvedWhiteDomainRule,
	groups []accRoutingGroup,
	defaultCode string,
	mode int,
) []policyRuleSourceStatus {
	statuses = normalizePolicySourceStatuses(statuses)
	for i := range statuses {
		status := &statuses[i]
		if status.Effective == 0 {
			if status.RenderReason == "" {
				status.RenderReason = "no-valid-rules"
			}
			continue
		}
		if status.Scope == "global" {
			status.Rendered = status.Effective
			if status.Action == "deny" {
				status.RenderReason = "global-direct-priority"
			} else {
				status.RenderReason = "global-default-exit-owner"
			}
			continue
		}
		code := normalizeExitCode(strings.TrimPrefix(status.Scope, "exit:"))
		sourceRules := scopedRulesForSource(rules, status.Source, status.Scope, status.Action)
		if status.Action == "proxy" {
			conflicts := 0
			for _, rule := range sourceRules {
				if !runtimeProxyContainsNormalized(whiteByCode[code], rule) && runtimeProxyContainsNormalized(originalWhiteByCode[code], rule) {
					conflicts++
				}
			}
			status.Conflicted = conflicts
			status.Rendered = max(0, status.Effective-conflicts)
			status.RenderReason = "explicit-group-owner"
			continue
		}
		if status.Action != "deny" {
			continue
		}
		owners := make(map[string]struct{})
		for _, rule := range sourceRules {
			if runtimeProxyContainsNormalized(originalWhiteByCode[code], rule) {
				status.Conflicted++
			}
			if owner := findOtherACCPolicyOwner(code, rule, whiteByCode, dynamic, groups); owner != "" {
				owners[owner] = struct{}{}
			}
		}
		if len(owners) > 0 {
			ownerCodes := make([]string, 0, len(owners))
			for owner := range owners {
				ownerCodes = append(ownerCodes, owner)
			}
			sort.Strings(ownerCodes)
			status.Rendered = 0
			status.RenderReason = "owned-by-" + strings.Join(ownerCodes, ",")
			continue
		}
		if code == defaultCode && mode != accModeFullTunnel {
			status.Rendered = status.Effective
			status.RenderReason = "default-exit-deny-direct-override"
			continue
		}
		if code == defaultCode {
			status.Rendered = 0
			status.RenderReason = "mode-0-default-exit-policy-unsatisfiable"
			continue
		}
		status.Rendered = 0
		status.RenderReason = fmt.Sprintf("default-exit-is-%s-and-no-%s-owner-conflict", firstNonEmpty(defaultCode, "UNKNOWN"), firstNonEmpty(code, "UNKNOWN"))
	}
	return statuses
}

func scopedRulesForSource(rules []normalizedPolicyRule, source, scope, action string) []normalizedPolicyRule {
	var out []normalizedPolicyRule
	for _, rule := range rules {
		if rule.Source == source && rule.Scope == scope && rule.Action == action {
			out = append(out, rule)
		}
	}
	return out
}

func runtimeProxyContainsNormalized(rules runtimePolicyRules, target normalizedPolicyRule) bool {
	for _, rule := range runtimeProxyRulesAsNormalized(rules) {
		if denyMatchesWhiteRule(target, rule) || denyMatchesWhiteRule(rule, target) {
			return true
		}
	}
	return false
}
