package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

type normalizedPolicyRule struct {
	Action     string `json:"action"`
	Kind       string `json:"kind"`
	Value      string `json:"value"`
	Scope      string `json:"scope"`
	GroupCode  string `json:"groupCode,omitempty"`
	Source     string `json:"source"`
	Generation string `json:"generation"`
}

type policyRuleSourceStatus struct {
	Source       string `json:"source"`
	Scope        string `json:"scope"`
	Action       string `json:"action"`
	GroupCode    string `json:"groupCode,omitempty"`
	Digest       string `json:"digest"`
	Loaded       int    `json:"loaded"`
	Invalid      int    `json:"invalid"`
	Deduplicated int    `json:"deduplicated"`
	Conflicted   int    `json:"conflicted"`
	Effective    int    `json:"effective"`
	Rendered     int    `json:"rendered"`
	RenderReason string `json:"renderReason"`
}

type runtimePolicyRules struct {
	DirectDomains        []string `json:"directDomains,omitempty"`
	DirectDomainSuffixes []string `json:"directDomainSuffixes,omitempty"`
	DirectDomainKeywords []string `json:"directDomainKeywords,omitempty"`
	DirectCIDRs          []string `json:"directCidrs,omitempty"`
	DirectPorts          []string `json:"directPorts,omitempty"`

	ProxyDomains        []string `json:"proxyDomains,omitempty"`
	ProxyDomainSuffixes []string `json:"proxyDomainSuffixes,omitempty"`
	ProxyDomainKeywords []string `json:"proxyDomainKeywords,omitempty"`
	ProxyCIDRs          []string `json:"proxyCidrs,omitempty"`
	ProxyPorts          []string `json:"proxyPorts,omitempty"`

	ScopedRules   []normalizedPolicyRule   `json:"scopedRules,omitempty"`
	PolicySources []policyRuleSourceStatus `json:"policySources,omitempty"`
}

type policyPackageCandidate struct {
	Name        string         `json:"name"`
	Size        int64          `json:"size,omitempty"`
	RootType    string         `json:"rootType,omitempty"`
	Keys        []string       `json:"keys,omitempty"`
	Score       int            `json:"score,omitempty"`
	DecodeError string         `json:"decodeError,omitempty"`
	Preview     string         `json:"preview,omitempty"`
	Data        map[string]any `json:"data,omitempty"`
}

type policyPackageSnapshot struct {
	MsgType        string                   `json:"msgType"`
	Selected       string                   `json:"selected,omitempty"`
	ArchiveEntries int                      `json:"archiveEntries,omitempty"`
	JSONEntries    int                      `json:"jsonEntries,omitempty"`
	Candidates     []policyPackageCandidate `json:"candidates,omitempty"`
	Errors         []string                 `json:"errors,omitempty"`
}

type policyArchiveEntry struct {
	Name       string
	BaseName   string
	Size       int64
	Bytes      []byte
	RootType   string
	JSONValue  any
	JSONObject map[string]any
}

func (r runtimePolicyRules) normalized() runtimePolicyRules {
	r.DirectDomains = normalizeStringList(r.DirectDomains)
	r.DirectDomainSuffixes = normalizeStringList(r.DirectDomainSuffixes)
	r.DirectDomainKeywords = normalizeStringList(r.DirectDomainKeywords)
	r.DirectCIDRs = normalizeStringList(r.DirectCIDRs)
	r.DirectPorts = normalizeStringList(r.DirectPorts)
	r.ProxyDomains = normalizeStringList(r.ProxyDomains)
	r.ProxyDomainSuffixes = normalizeStringList(r.ProxyDomainSuffixes)
	r.ProxyDomainKeywords = normalizeStringList(r.ProxyDomainKeywords)
	r.ProxyCIDRs = normalizeStringList(r.ProxyCIDRs)
	r.ProxyPorts = normalizeStringList(r.ProxyPorts)
	r.ScopedRules = normalizeScopedPolicyRules(r.ScopedRules)
	r.PolicySources = normalizePolicySourceStatuses(r.PolicySources)
	return r
}

func (r runtimePolicyRules) empty() bool {
	return len(r.DirectDomains) == 0 &&
		len(r.DirectDomainSuffixes) == 0 &&
		len(r.DirectDomainKeywords) == 0 &&
		len(r.DirectCIDRs) == 0 &&
		len(r.DirectPorts) == 0 &&
		len(r.ProxyDomains) == 0 &&
		len(r.ProxyDomainSuffixes) == 0 &&
		len(r.ProxyDomainKeywords) == 0 &&
		len(r.ProxyCIDRs) == 0 &&
		len(r.ProxyPorts) == 0 &&
		len(r.ScopedRules) == 0 &&
		len(r.PolicySources) == 0
}

func mergeRuntimePolicyRules(items ...runtimePolicyRules) runtimePolicyRules {
	var out runtimePolicyRules
	for _, item := range items {
		out.DirectDomains = append(out.DirectDomains, item.DirectDomains...)
		out.DirectDomainSuffixes = append(out.DirectDomainSuffixes, item.DirectDomainSuffixes...)
		out.DirectDomainKeywords = append(out.DirectDomainKeywords, item.DirectDomainKeywords...)
		out.DirectCIDRs = append(out.DirectCIDRs, item.DirectCIDRs...)
		out.DirectPorts = append(out.DirectPorts, item.DirectPorts...)
		out.ProxyDomains = append(out.ProxyDomains, item.ProxyDomains...)
		out.ProxyDomainSuffixes = append(out.ProxyDomainSuffixes, item.ProxyDomainSuffixes...)
		out.ProxyDomainKeywords = append(out.ProxyDomainKeywords, item.ProxyDomainKeywords...)
		out.ProxyCIDRs = append(out.ProxyCIDRs, item.ProxyCIDRs...)
		out.ProxyPorts = append(out.ProxyPorts, item.ProxyPorts...)
		out.ScopedRules = append(out.ScopedRules, item.ScopedRules...)
		out.PolicySources = append(out.PolicySources, item.PolicySources...)
	}
	return out.normalized()
}

func normalizeScopedPolicyRules(items []normalizedPolicyRule) []normalizedPolicyRule {
	seen := make(map[string]struct{}, len(items))
	out := make([]normalizedPolicyRule, 0, len(items))
	for _, item := range items {
		item.Action = strings.ToLower(strings.TrimSpace(item.Action))
		item.Kind = strings.ToLower(strings.TrimSpace(item.Kind))
		item.Value = strings.TrimSpace(item.Value)
		item.Scope = normalizePolicyScope(item.Scope, item.GroupCode)
		item.GroupCode = normalizeExitCode(item.GroupCode)
		item.Source = strings.TrimSpace(item.Source)
		item.Generation = strings.TrimSpace(item.Generation)
		if item.Action == "" || item.Kind == "" || item.Value == "" || item.Scope == "" {
			continue
		}
		key := strings.Join([]string{item.Action, item.Kind, item.Value, item.Scope, item.Source}, "\x00")
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		return scopedPolicyRuleKey(out[i]) < scopedPolicyRuleKey(out[j])
	})
	return out
}

func normalizePolicySourceStatuses(items []policyRuleSourceStatus) []policyRuleSourceStatus {
	byKey := make(map[string]policyRuleSourceStatus, len(items))
	for _, item := range items {
		item.Source = strings.TrimSpace(item.Source)
		item.Action = strings.ToLower(strings.TrimSpace(item.Action))
		item.GroupCode = normalizeExitCode(item.GroupCode)
		item.Scope = normalizePolicyScope(item.Scope, item.GroupCode)
		item.Digest = strings.TrimSpace(item.Digest)
		item.RenderReason = strings.TrimSpace(item.RenderReason)
		if item.Source == "" || item.Scope == "" {
			continue
		}
		key := item.Scope + "\x00" + item.Action + "\x00" + item.Source
		if existing, ok := byKey[key]; ok {
			existing.Loaded = max(existing.Loaded, item.Loaded)
			existing.Invalid = max(existing.Invalid, item.Invalid)
			existing.Deduplicated = max(existing.Deduplicated, item.Deduplicated)
			existing.Conflicted = max(existing.Conflicted, item.Conflicted)
			existing.Effective = max(existing.Effective, item.Effective)
			existing.Rendered = max(existing.Rendered, item.Rendered)
			if existing.Digest == "" {
				existing.Digest = item.Digest
			}
			if existing.RenderReason == "" {
				existing.RenderReason = item.RenderReason
			}
			byKey[key] = existing
			continue
		}
		byKey[key] = item
	}
	keys := make([]string, 0, len(byKey))
	for key := range byKey {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]policyRuleSourceStatus, 0, len(keys))
	for _, key := range keys {
		out = append(out, byKey[key])
	}
	return out
}

func normalizePolicyScope(scope, groupCode string) string {
	scope = strings.TrimSpace(scope)
	if strings.EqualFold(scope, "global") {
		return "global"
	}
	if strings.HasPrefix(strings.ToLower(scope), "exit:") {
		code := normalizeExitCode(strings.TrimSpace(scope[len("exit:"):]))
		if code != "" {
			return "exit:" + code
		}
	}
	if code := normalizeExitCode(groupCode); code != "" {
		return "exit:" + code
	}
	return ""
}

func scopedPolicyRuleKey(rule normalizedPolicyRule) string {
	return strings.Join([]string{rule.Scope, rule.Action, rule.Kind, rule.Value, rule.Source}, "\x00")
}

func hasScopedPolicyRule(rules []normalizedPolicyRule, action, scope, kind, value string) bool {
	for _, rule := range rules {
		if rule.Action == action && rule.Scope == scope && rule.Kind == kind && rule.Value == value {
			return true
		}
	}
	return false
}

func appendRuntimePolicyRules(sb *strings.Builder, rules runtimePolicyRules) {
	appendRuntimePolicyRulesWithProxy(sb, rules, "PROXY")
}

func appendRuntimePolicyRulesWithProxy(sb *strings.Builder, rules runtimePolicyRules, proxyAction string) {
	rules = rules.normalized()
	proxyAction = strings.TrimSpace(proxyAction)
	if proxyAction == "" {
		proxyAction = "PROXY"
	}
	appendDirectPolicyRules(sb, rules)
	appendProxyPolicyRulesWithProxy(sb, rules, proxyAction)
}

func appendDirectPolicyRules(sb *strings.Builder, rules runtimePolicyRules) {
	rules = rules.normalized()
	for _, v := range rules.DirectDomains {
		sb.WriteString(fmt.Sprintf("  - DOMAIN,%s,DIRECT\n", v))
	}
	for _, v := range rules.DirectDomainSuffixes {
		sb.WriteString(fmt.Sprintf("  - DOMAIN-SUFFIX,%s,DIRECT\n", v))
	}
	for _, v := range rules.DirectDomainKeywords {
		sb.WriteString(fmt.Sprintf("  - DOMAIN-KEYWORD,%s,DIRECT\n", v))
	}
	for _, v := range rules.DirectCIDRs {
		sb.WriteString(fmt.Sprintf("  - IP-CIDR,%s,DIRECT,no-resolve\n", v))
	}
	for _, v := range rules.DirectPorts {
		sb.WriteString(fmt.Sprintf("  - DST-PORT,%s,DIRECT\n", v))
	}
}

func appendProxyPolicyRulesWithProxy(sb *strings.Builder, rules runtimePolicyRules, proxyAction string) {
	rules = rules.normalized()
	proxyAction = strings.TrimSpace(proxyAction)
	if proxyAction == "" {
		proxyAction = "PROXY"
	}
	for _, v := range rules.ProxyDomains {
		sb.WriteString(fmt.Sprintf("  - DOMAIN,%s,%s\n", v, proxyAction))
	}
	for _, v := range rules.ProxyDomainSuffixes {
		sb.WriteString(fmt.Sprintf("  - DOMAIN-SUFFIX,%s,%s\n", v, proxyAction))
	}
	for _, v := range rules.ProxyDomainKeywords {
		sb.WriteString(fmt.Sprintf("  - DOMAIN-KEYWORD,%s,%s\n", v, proxyAction))
	}
	for _, v := range rules.ProxyCIDRs {
		sb.WriteString(fmt.Sprintf("  - IP-CIDR,%s,%s,no-resolve\n", v, proxyAction))
	}
	for _, v := range rules.ProxyPorts {
		sb.WriteString(fmt.Sprintf("  - DST-PORT,%s,%s\n", v, proxyAction))
	}
}

func extractPolicyPackageFromTarGz(archiveBytes []byte, msgType string) (map[string]any, string, policyPackageSnapshot, error) {
	zr, err := gzip.NewReader(bytes.NewReader(archiveBytes))
	if err != nil {
		return nil, "", policyPackageSnapshot{}, fmt.Errorf("gzip open: %w", err)
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	snapshot := policyPackageSnapshot{MsgType: strings.ToUpper(strings.TrimSpace(msgType))}
	entries := make([]policyArchiveEntry, 0, 8)
	var best map[string]any
	var bestName string
	bestScore := -1
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", snapshot, fmt.Errorf("tar read: %w", err)
		}
		if hdr == nil || hdr.FileInfo().IsDir() {
			continue
		}
		snapshot.ArchiveEntries++
		name := strings.ToLower(filepath.Base(hdr.Name))
		b, err := io.ReadAll(tr)
		if err != nil {
			snapshot.Errors = append(snapshot.Errors, fmt.Sprintf("%s: read error: %v", hdr.Name, err))
			continue
		}
		entry := policyArchiveEntry{
			Name:     hdr.Name,
			BaseName: name,
			Size:     hdr.Size,
			Bytes:    b,
			RootType: "non-json",
		}
		if !strings.HasSuffix(name, ".json") {
			snapshot.Candidates = append(snapshot.Candidates, policyPackageCandidate{
				Name:     hdr.Name,
				Size:     hdr.Size,
				RootType: "non-json",
				Preview:  previewPolicyBytes(b),
			})
			entries = append(entries, entry)
			continue
		}
		snapshot.JSONEntries++
		decoded, rootType, decodeErr := decodePolicyJSONDocument(b)
		entry.RootType = rootType
		candidate := policyPackageCandidate{
			Name:     hdr.Name,
			Size:     hdr.Size,
			RootType: rootType,
			Preview:  previewPolicyBytes(b),
		}
		if decodeErr != nil {
			candidate.DecodeError = decodeErr.Error()
			snapshot.Errors = append(snapshot.Errors, fmt.Sprintf("%s: decode error: %v", hdr.Name, decodeErr))
			snapshot.Candidates = append(snapshot.Candidates, candidate)
			entries = append(entries, entry)
			continue
		}
		entry.JSONValue = decoded
		obj, ok := decoded.(map[string]any)
		if !ok {
			snapshot.Candidates = append(snapshot.Candidates, candidate)
			entries = append(entries, entry)
			continue
		}
		entry.JSONObject = obj
		candidate.Keys = mapKeysOf(obj)
		candidate.Data = obj
		score := scorePolicyPackageCandidate(msgType, hdr.Name, obj)
		candidate.Score = score
		snapshot.Candidates = append(snapshot.Candidates, candidate)
		entries = append(entries, entry)
		if score > bestScore {
			bestScore = score
			best = obj
			bestName = hdr.Name
		}
	}
	switch strings.ToUpper(strings.TrimSpace(msgType)) {
	case "BLACK_WHITE":
		payload, source, errs, ok := buildBlackWhitePayloadFromArchive(entries)
		snapshot.Errors = append(snapshot.Errors, errs...)
		if ok {
			snapshot.Selected = source
			return payload, source, snapshot, nil
		}
	case "HOSTNAME":
		payload, source, ok := buildHostnamePayloadFromArchive(entries)
		if ok {
			snapshot.Selected = source
			return payload, source, snapshot, nil
		}
	}
	if best == nil {
		return nil, "", snapshot, fmt.Errorf("no policy json found in package")
	}
	snapshot.Selected = bestName
	return best, bestName, snapshot, nil
}

func decodePolicyJSONDocument(raw []byte) (any, string, error) {
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, "", err
	}
	switch decoded.(type) {
	case map[string]any:
		return decoded, "object", nil
	case []any:
		return decoded, "array", nil
	case string:
		return decoded, "string", nil
	case float64:
		return decoded, "number", nil
	case bool:
		return decoded, "bool", nil
	case nil:
		return decoded, "null", nil
	default:
		return decoded, fmt.Sprintf("%T", decoded), nil
	}
}

func previewPolicyBytes(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	s := strings.TrimSpace(string(raw))
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.Join(strings.Fields(s), " ")
	const maxLen = 240
	if len(s) > maxLen {
		return s[:maxLen] + "..."
	}
	return s
}

func scorePolicyPackageCandidate(msgType, name string, obj map[string]any) int {
	if obj == nil {
		return -1
	}
	upperMsgType := strings.ToUpper(strings.TrimSpace(msgType))
	if (hasSaseLinks(obj) || hasAccGroups(obj)) && !(upperMsgType == "BLACK_WHITE" && looksLikeBlackWhiteManifest(obj)) {
		return -100
	}
	score := 0
	lowerName := strings.ToLower(strings.TrimSpace(name))
	flatKeys := strings.ToLower(strings.Join(flattenObjectKeys(obj, 4), ","))
	switch upperMsgType {
	case "HOSTNAME":
		if strings.Contains(lowerName, "host") || strings.Contains(lowerName, "domain") || strings.Contains(lowerName, "dns") {
			score += 8
		}
		if strings.Contains(flatKeys, "host") || strings.Contains(flatKeys, "domain") || strings.Contains(flatKeys, "dns") {
			score += 8
		}
		rules := decodeHostnamePolicyRules(obj)
		score += policyRuleCount(rules) * 2
	case "BLACK_WHITE":
		if strings.Contains(lowerName, "black") || strings.Contains(lowerName, "white") || strings.Contains(lowerName, "policy") || strings.Contains(lowerName, "rule") {
			score += 8
		}
		if looksLikeBlackWhiteManifest(obj) {
			score += 32
		}
		for _, token := range []string{"black", "white", "domain", "dns", "cidr", "ip", "port", "allow", "deny"} {
			if strings.Contains(flatKeys, token) {
				score += 2
			}
		}
		rules := decodeBlackWhitePolicyRules(obj)
		score += policyRuleCount(rules) * 2
	case "IP_GROUP":
		if strings.Contains(lowerName, "ip") || strings.Contains(lowerName, "cidr") || strings.Contains(lowerName, "network") {
			score += 8
		}
		for _, token := range []string{"ip", "cidr", "network", "white", "black", "allow", "deny"} {
			if strings.Contains(flatKeys, token) {
				score += 2
			}
		}
		rules := decodeIPGroupPolicyRules(obj)
		score += policyRuleCount(rules) * 2
	case "PORT_GROUP":
		if strings.Contains(lowerName, "port") {
			score += 8
		}
		for _, token := range []string{"port", "white", "black", "allow", "deny"} {
			if strings.Contains(flatKeys, token) {
				score += 2
			}
		}
		rules := decodePortGroupPolicyRules(obj)
		score += policyRuleCount(rules) * 2
	}
	if score == 0 {
		score = 1
	}
	return score
}

func looksLikeBlackWhiteManifest(obj map[string]any) bool {
	if obj == nil {
		return false
	}
	groups, ok := obj["groups"].([]any)
	if !ok || len(groups) == 0 {
		return false
	}
	for _, item := range groups {
		group, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if blackWhiteSchemaVersion(obj) >= 2 {
			if _, hasSelection := group["selection"].(map[string]any); hasSelection {
				return true
			}
			if effective, hasEffective := group["effective"].(map[string]any); hasEffective {
				for _, key := range []string{"whiteDomainRef", "blackDomainRef", "whiteIpRef", "blackIpRef", "whitePortRef", "blackPortRef"} {
					if ref, _ := effective[key].(string); strings.TrimSpace(ref) != "" {
						return true
					}
				}
			}
		}
		for _, key := range []string{"whiteDomain", "blackDomain", "whiteDns", "whiteIp", "blackIp", "whitePort", "blackPort"} {
			if ref, _ := group[key].(string); strings.TrimSpace(ref) != "" {
				return true
			}
		}
	}
	return false
}

func buildBlackWhitePayloadFromArchive(entries []policyArchiveEntry) (map[string]any, string, []string, bool) {
	manifest, ok := findBlackWhiteManifestEntry(entries)
	if !ok || manifest.JSONObject == nil {
		return nil, "", nil, false
	}
	index := buildPolicyArchiveEntryIndex(entries)
	payload := promoteV2EffectivePolicyRefs(cloneMapAny(manifest.JSONObject))
	groups, _ := payload["groups"].([]any)
	enrichedGroups := make([]any, 0, len(groups))
	var errs []string
	for i, item := range groups {
		group, ok := item.(map[string]any)
		if !ok {
			enrichedGroups = append(enrichedGroups, item)
			continue
		}
		enriched := cloneMapAny(group)
		for refKey, dataKey := range map[string]string{
			"whiteDomain": "whiteDomainData",
			"blackDomain": "blackDomainData",
			"whiteDns":    "whiteDnsData",
			"whiteIp":     "whiteIpData",
			"blackIp":     "blackIpData",
			"whitePort":   "whitePortData",
			"blackPort":   "blackPortData",
		} {
			ref, _ := group[refKey].(string)
			ref = strings.TrimSpace(ref)
			if ref == "" {
				continue
			}
			tokens, found := readPolicyArchiveTextTokens(index, ref)
			if !found {
				errs = append(errs, fmt.Sprintf("groups[%d].%s missing archive entry %q", i, refKey, ref))
				continue
			}
			if len(tokens) > 0 {
				enriched[dataKey] = stringSliceToAny(tokens)
			}
		}
		enrichedGroups = append(enrichedGroups, enriched)
	}
	payload["groups"] = enrichedGroups
	return payload, manifest.Name, errs, true
}

func extractAnySlice(value any) []any {
	items, _ := value.([]any)
	return items
}

func findBlackWhiteManifestEntry(entries []policyArchiveEntry) (policyArchiveEntry, bool) {
	var best policyArchiveEntry
	bestScore := -1
	for _, entry := range entries {
		if entry.JSONObject == nil || !looksLikeBlackWhiteManifest(entry.JSONObject) {
			continue
		}
		score := 0
		if entry.BaseName == "config.json" {
			score += 16
		}
		score += scorePolicyPackageCandidate("BLACK_WHITE", entry.Name, entry.JSONObject)
		if score > bestScore {
			bestScore = score
			best = entry
		}
	}
	return best, bestScore >= 0
}

func buildHostnamePayloadFromArchive(entries []policyArchiveEntry) (map[string]any, string, bool) {
	domains := make([]string, 0, 16)
	entryPayloads := make([]any, 0, len(entries))
	source := ""
	for _, entry := range entries {
		if len(entry.Bytes) == 0 {
			continue
		}
		tokens := extractTextPolicyDomainTokens(entry.Bytes)
		if len(tokens) == 0 {
			continue
		}
		if source == "" {
			source = entry.Name
		}
		domains = append(domains, tokens...)
		entryPayloads = append(entryPayloads, map[string]any{
			"name":    entry.Name,
			"domains": stringSliceToAny(tokens),
		})
	}
	domains = normalizeStringList(domains)
	if len(domains) == 0 {
		return nil, "", false
	}
	return map[string]any{
		"domains": stringSliceToAny(domains),
		"entries": entryPayloads,
	}, source, true
}

func buildPolicyArchiveEntryIndex(entries []policyArchiveEntry) map[string]policyArchiveEntry {
	out := make(map[string]policyArchiveEntry, len(entries)*2)
	for _, entry := range entries {
		full := strings.ToLower(strings.TrimSpace(entry.Name))
		base := strings.ToLower(strings.TrimSpace(entry.BaseName))
		if full != "" {
			out[full] = entry
		}
		if base != "" {
			if _, ok := out[base]; !ok {
				out[base] = entry
			}
		}
	}
	return out
}

func readPolicyArchiveTextTokens(index map[string]policyArchiveEntry, ref string) ([]string, bool) {
	key := strings.ToLower(strings.TrimSpace(ref))
	if key == "" {
		return nil, false
	}
	entry, ok := index[key]
	if !ok {
		entry, ok = index[strings.ToLower(filepath.Base(key))]
		if !ok {
			return nil, false
		}
	}
	return extractTextPolicyTokens(entry.Bytes), true
}

func readPolicyFileTextTokens(path string) ([]string, bool) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return extractTextPolicyTokens(raw), true
}

func extractTextPolicyDomainTokens(raw []byte) []string {
	tokens := extractTextPolicyTokens(raw)
	out := make([]string, 0, len(tokens))
	for _, token := range tokens {
		normalized, ok := normalizeDomainPatternToken(token)
		if ok {
			out = append(out, normalized)
		}
	}
	return normalizeStringList(out)
}

func normalizeDomainPatternToken(raw string) (string, bool) {
	kind, normalized, ok := classifyDomainPattern(raw)
	if !ok {
		return "", false
	}
	switch kind {
	case "exact":
		return normalized, true
	case "suffix":
		return "*." + normalized, true
	case "keyword":
		return "*" + normalized + "*", true
	default:
		return "", false
	}
}

func extractTextPolicyTokens(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	fields := strings.FieldsFunc(string(raw), func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(",;|()[]{}=<>", r)
	})
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		v := strings.TrimSpace(field)
		v = strings.Trim(v, "\"'`")
		v = strings.Trim(v, ",;")
		if v == "" {
			continue
		}
		out = append(out, v)
	}
	return out
}

func stringSliceToAny(items []string) []any {
	if len(items) == 0 {
		return nil
	}
	out := make([]any, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

func flattenObjectKeys(root map[string]any, maxDepth int) []string {
	keys := make([]string, 0, 32)
	seen := make(map[string]struct{})
	var walk func(prefix string, v any, depth int)
	walk = func(prefix string, v any, depth int) {
		if depth > maxDepth || v == nil {
			return
		}
		switch vv := v.(type) {
		case map[string]any:
			for k, child := range vv {
				key := strings.ToLower(strings.TrimSpace(k))
				if key == "" {
					continue
				}
				full := key
				if prefix != "" {
					full = prefix + "." + key
				}
				if _, ok := seen[full]; !ok {
					seen[full] = struct{}{}
					keys = append(keys, full)
				}
				walk(full, child, depth+1)
			}
		case []any:
			for _, child := range vv {
				walk(prefix, child, depth+1)
			}
		}
	}
	walk("", root, 0)
	sort.Strings(keys)
	return keys
}

func decodeHostnamePolicyRules(root map[string]any) runtimePolicyRules {
	var out runtimePolicyRules
	walkPolicyValues(root, "", func(path string, value any) {
		s, ok := value.(string)
		if !ok {
			return
		}
		kind, normalized, ok := classifyDomainPattern(s)
		if !ok {
			return
		}
		switch kind {
		case "exact":
			out.ProxyDomains = append(out.ProxyDomains, normalized)
		case "suffix":
			out.ProxyDomainSuffixes = append(out.ProxyDomainSuffixes, normalized)
		case "keyword":
			out.ProxyDomainKeywords = append(out.ProxyDomainKeywords, normalized)
		}
	})
	return out.normalized()
}

func decodeBlackWhitePolicyRules(root map[string]any) runtimePolicyRules {
	var out runtimePolicyRules
	if runtimePolicy, ok := root["runtimePolicy"].(map[string]any); ok {
		if rules, ok := decodeBlackWhiteRuntimePolicyRules(runtimePolicy); ok {
			out = mergeRuntimePolicyRules(out, rules)
		}
	}
	for _, spec := range []struct {
		key, action, valueType string
	}{
		{key: "blackDomain", action: "direct", valueType: "domain"},
		{key: "blackIp", action: "direct", valueType: "ip"},
		{key: "blackPort", action: "direct", valueType: "port"},
		{key: "whiteDomain", action: "proxy", valueType: "domain"},
		{key: "whiteIp", action: "proxy", valueType: "ip"},
		{key: "whitePort", action: "proxy", valueType: "port"},
	} {
		appendBlackWhitePolicyValue(&out, spec.action, spec.valueType, root[spec.key])
	}
	scopedRules, statuses := decodeScopedBlackWhiteGroupRules(root)
	out.ScopedRules = append(out.ScopedRules, scopedRules...)
	out.PolicySources = append(out.PolicySources, statuses...)
	for _, rule := range scopedRules {
		if rule.Scope == "global" {
			appendNormalizedGlobalPolicyRule(&out, rule)
		}
	}
	return out.normalized()
}

func appendBlackWhitePolicyValue(out *runtimePolicyRules, action, valueType string, raw any) {
	walkPolicyValues(raw, "", func(_ string, value any) {
		text, ok := stringifyPolicyScalar(value)
		if !ok {
			return
		}
		switch valueType {
		case "domain":
			appendPolicyString(out, action, valueType, text)
		case "ip":
			appendPolicyIPString(out, action, text)
		case "port":
			appendPolicyPortString(out, action, text)
		}
	})
}

func decodeScopedBlackWhiteGroupRules(root map[string]any) ([]normalizedPolicyRule, []policyRuleSourceStatus) {
	groups, _ := root["groups"].([]any)
	var rules []normalizedPolicyRule
	var statuses []policyRuleSourceStatus
	for index, rawGroup := range groups {
		group, ok := rawGroup.(map[string]any)
		if !ok {
			continue
		}
		code, _ := group["code"].(string)
		code = normalizeExitCode(code)
		if code == "" {
			if name, _ := group["name"].(string); strings.TrimSpace(name) != "" {
				code = normalizeExitCode(name)
			}
		}
		for _, spec := range []struct {
			key, dataKey, action, valueType string
		}{
			{key: "blackDomain", dataKey: "blackDomainData", action: "deny", valueType: "domain"},
			{key: "blackIp", dataKey: "blackIpData", action: "deny", valueType: "ip"},
			{key: "blackPort", dataKey: "blackPortData", action: "deny", valueType: "port"},
			{key: "whiteDomain", dataKey: "whiteDomainData", action: "proxy", valueType: "domain"},
			{key: "whiteIp", dataKey: "whiteIpData", action: "proxy", valueType: "ip"},
			{key: "whitePort", dataKey: "whitePortData", action: "proxy", valueType: "port"},
		} {
			values := policyScalarValues(group[spec.dataKey])
			ref, _ := group[spec.key].(string)
			ref = strings.TrimSpace(ref)
			if len(values) == 0 && ref != "" && !looksLikePolicyFileReference(ref) {
				values = []string{ref}
			}
			if len(values) == 0 && ref == "" {
				continue
			}
			source := ref
			if source == "" {
				source = fmt.Sprintf("inline:groups[%d].%s", index, spec.key)
			}
			scopeValue := firstStringValue(group[spec.key+"Scope"], group["scope"])
			scope := normalizePolicyScope(scopeValue, code)
			if scope == "" {
				scope = "exit:" + firstNonEmpty(code, "UNKNOWN")
			}
			status := policyRuleSourceStatus{Source: source, Scope: scope, Action: spec.action, GroupCode: code, Loaded: len(values)}
			seen := make(map[string]struct{}, len(values))
			var sourceRules []normalizedPolicyRule
			for _, value := range values {
				rule, valid := normalizeScopedPolicyToken(spec.action, spec.valueType, value, scope, code, source)
				if !valid {
					status.Invalid++
					continue
				}
				key := rule.Action + "\x00" + rule.Kind + "\x00" + rule.Value
				if _, exists := seen[key]; exists {
					status.Deduplicated++
					continue
				}
				seen[key] = struct{}{}
				sourceRules = append(sourceRules, rule)
			}
			generation := policyContentDigest(values)
			for i := range sourceRules {
				sourceRules[i].Generation = generation
			}
			status.Digest = generation
			status.Effective = len(sourceRules)
			if len(values) == 0 && ref != "" {
				status.RenderReason = "referenced-file-data-unavailable"
			}
			rules = append(rules, sourceRules...)
			statuses = append(statuses, status)
		}
	}
	return normalizeScopedPolicyRules(rules), normalizePolicySourceStatuses(statuses)
}

func policyScalarValues(raw any) []string {
	var out []string
	walkPolicyValues(raw, "", func(_ string, value any) {
		if text, ok := stringifyPolicyScalar(value); ok {
			out = append(out, strings.TrimSpace(text))
		}
	})
	return out
}

func firstStringValue(values ...any) string {
	for _, value := range values {
		if text, ok := value.(string); ok && strings.TrimSpace(text) != "" {
			return strings.TrimSpace(text)
		}
	}
	return ""
}

func normalizeScopedPolicyToken(action, valueType, raw, scope, groupCode, source string) (normalizedPolicyRule, bool) {
	rule := normalizedPolicyRule{
		Action: strings.ToLower(strings.TrimSpace(action)), Scope: normalizePolicyScope(scope, groupCode),
		GroupCode: normalizeExitCode(groupCode), Source: strings.TrimSpace(source),
	}
	switch valueType {
	case "domain":
		kind, value, ok := classifyDomainPattern(raw)
		if !ok {
			return normalizedPolicyRule{}, false
		}
		switch kind {
		case "exact":
			rule.Kind = "domain"
		case "suffix":
			rule.Kind = "domain-suffix"
		case "keyword":
			rule.Kind = "domain-keyword"
		default:
			return normalizedPolicyRule{}, false
		}
		rule.Value = value
	case "ip":
		prefix, ok := parsePolicyPrefix(raw)
		if !ok {
			return normalizedPolicyRule{}, false
		}
		rule.Kind = "cidr"
		rule.Value = prefix.String()
	case "port":
		value := strings.TrimSpace(raw)
		if !looksLikePortToken(value) {
			return normalizedPolicyRule{}, false
		}
		rule.Kind = "port"
		rule.Value = value
	default:
		return normalizedPolicyRule{}, false
	}
	return rule, rule.Action != "" && rule.Scope != ""
}

func appendNormalizedGlobalPolicyRule(out *runtimePolicyRules, rule normalizedPolicyRule) {
	if out == nil || rule.Scope != "global" {
		return
	}
	direct := rule.Action == "deny" || rule.Action == "direct"
	switch rule.Kind {
	case "domain":
		if direct {
			out.DirectDomains = append(out.DirectDomains, rule.Value)
		} else {
			out.ProxyDomains = append(out.ProxyDomains, rule.Value)
		}
	case "domain-suffix":
		if direct {
			out.DirectDomainSuffixes = append(out.DirectDomainSuffixes, rule.Value)
		} else {
			out.ProxyDomainSuffixes = append(out.ProxyDomainSuffixes, rule.Value)
		}
	case "domain-keyword":
		if direct {
			out.DirectDomainKeywords = append(out.DirectDomainKeywords, rule.Value)
		} else {
			out.ProxyDomainKeywords = append(out.ProxyDomainKeywords, rule.Value)
		}
	case "cidr":
		if direct {
			out.DirectCIDRs = append(out.DirectCIDRs, rule.Value)
		} else {
			out.ProxyCIDRs = append(out.ProxyCIDRs, rule.Value)
		}
	case "port":
		if direct {
			out.DirectPorts = append(out.DirectPorts, rule.Value)
		} else {
			out.ProxyPorts = append(out.ProxyPorts, rule.Value)
		}
	}
}

func policyContentDigest(values []string) string {
	normalized := append([]string(nil), values...)
	for i := range normalized {
		normalized[i] = strings.TrimSpace(normalized[i])
	}
	sort.Strings(normalized)
	sum := sha256.Sum256([]byte(strings.Join(normalized, "\n")))
	return hex.EncodeToString(sum[:])
}

func decodeBlackWhiteRuntimePolicyRules(runtimePolicy map[string]any) (runtimePolicyRules, bool) {
	var out runtimePolicyRules
	appendBlackWhiteRuntimePolicyStrings(&out, "direct", "domain", runtimePolicy["blackDomain"])
	appendBlackWhiteRuntimePolicyStrings(&out, "direct", "ip", runtimePolicy["blackIp"])
	appendBlackWhiteRuntimePolicyStrings(&out, "direct", "port", runtimePolicy["blackPort"])
	appendBlackWhiteRuntimePolicyStrings(&out, "proxy", "domain", runtimePolicy["whiteDomain"])
	appendBlackWhiteRuntimePolicyStrings(&out, "proxy", "ip", runtimePolicy["whiteIp"])
	appendBlackWhiteRuntimePolicyStrings(&out, "proxy", "port", runtimePolicy["whitePort"])
	return out, !out.empty()
}

func appendBlackWhiteRuntimePolicyStrings(out *runtimePolicyRules, action, valueType string, raw any) {
	for _, item := range extractAnySlice(raw) {
		text, ok := stringifyPolicyScalar(item)
		if !ok {
			continue
		}
		switch valueType {
		case "domain":
			appendPolicyString(out, action, "runtimePolicy."+action+"Domain", text)
		case "ip":
			appendPolicyIPString(out, action, text)
		case "port":
			appendPolicyPortString(out, action, text)
		}
	}
}

func decodeACCGroupPolicyRules(group edgeAccGroup, resolveFile func(string) string) runtimePolicyRules {
	var out runtimePolicyRules
	appendACCGroupPolicyFile(&out, "domain", group.WhiteDomain, resolveFile)
	appendACCGroupPolicyFile(&out, "ip", group.WhiteIP, resolveFile)
	appendACCGroupPolicyFile(&out, "port", group.WhitePort, resolveFile)
	return out.normalized()
}

func appendACCGroupPolicyFile(out *runtimePolicyRules, valueType, ref string, resolveFile func(string) string) {
	ref = strings.TrimSpace(ref)
	if ref == "" || resolveFile == nil {
		return
	}
	path := resolveFile(ref)
	tokens, ok := readPolicyFileTextTokens(path)
	if !ok {
		hostWarnf("acc group policy file unavailable: ref=%s path=%s", ref, path)
		return
	}
	for _, token := range tokens {
		switch valueType {
		case "domain":
			appendPolicyString(out, "proxy", "accGroup."+valueType, token)
		case "ip":
			appendPolicyIPString(out, "proxy", token)
		case "port":
			appendPolicyPortString(out, "proxy", token)
		}
	}
}

func decodeACCGroupDenyPolicyRules(group edgeAccGroup, resolveFile func(string) string) (runtimePolicyRules, []normalizedPolicyRule, []policyRuleSourceStatus) {
	code := normalizeExitCode(group.Code)
	var out runtimePolicyRules
	var scoped []normalizedPolicyRule
	var statuses []policyRuleSourceStatus
	for _, spec := range []struct {
		ref, valueType, explicitScope string
	}{
		{ref: group.BlackDomain, valueType: "domain", explicitScope: group.BlackDomainScope},
		{ref: group.BlackIP, valueType: "ip", explicitScope: group.BlackIPScope},
		{ref: group.BlackPort, valueType: "port", explicitScope: group.BlackPortScope},
	} {
		ref := strings.TrimSpace(spec.ref)
		if ref == "" {
			continue
		}
		scope := normalizePolicyScope(firstNonEmpty(spec.explicitScope, group.Scope), code)
		if scope == "" {
			scope = "exit:" + firstNonEmpty(code, "UNKNOWN")
		}
		status := policyRuleSourceStatus{Source: ref, Scope: scope, Action: "deny", GroupCode: code}
		var tokens []string
		if resolveFile != nil {
			path := resolveFile(ref)
			if values, ok := readPolicyFileTextTokens(path); ok {
				tokens = values
			} else {
				status.RenderReason = "referenced-file-unavailable"
			}
		}
		if len(tokens) == 0 && !looksLikePolicyFileReference(ref) {
			tokens = extractTextPolicyTokens([]byte(ref))
		}
		status.Loaded = len(tokens)
		status.Digest = policyContentDigest(tokens)
		seen := make(map[string]struct{}, len(tokens))
		for _, token := range tokens {
			rule, ok := normalizeScopedPolicyToken("deny", spec.valueType, token, scope, code, ref)
			if !ok {
				status.Invalid++
				continue
			}
			key := rule.Kind + "\x00" + rule.Value
			if _, exists := seen[key]; exists {
				status.Deduplicated++
				continue
			}
			seen[key] = struct{}{}
			rule.Generation = status.Digest
			scoped = append(scoped, rule)
			appendNormalizedDirectRule(&out, rule)
		}
		status.Effective = len(seen)
		if status.RenderReason == "" && status.Loaded == 0 {
			status.RenderReason = "referenced-file-empty"
		}
		statuses = append(statuses, status)
	}
	return out.normalized(), normalizeScopedPolicyRules(scoped), normalizePolicySourceStatuses(statuses)
}

func appendNormalizedDirectRule(out *runtimePolicyRules, rule normalizedPolicyRule) {
	rule.Scope = "global"
	rule.Action = "deny"
	appendNormalizedGlobalPolicyRule(out, rule)
}

func decodeIPGroupPolicyRules(root map[string]any) runtimePolicyRules {
	var out runtimePolicyRules
	walkPolicyValues(root, "", func(path string, value any) {
		raw, ok := stringifyPolicyScalar(value)
		if !ok {
			return
		}
		appendPolicyIPString(&out, "proxy", raw)
	})
	return out.normalized()
}

func decodePortGroupPolicyRules(root map[string]any) runtimePolicyRules {
	var out runtimePolicyRules
	walkPolicyValues(root, "", func(path string, value any) {
		raw, ok := stringifyPolicyScalar(value)
		if !ok {
			return
		}
		appendPolicyPortString(&out, "proxy", raw)
	})
	return out.normalized()
}

func decodeRuntimePolicyRulesByMessageType(root map[string]any, msgType string) runtimePolicyRules {
	switch strings.ToUpper(strings.TrimSpace(msgType)) {
	case "HOSTNAME":
		return decodeHostnamePolicyRules(root)
	case "BLACK_WHITE":
		return decodeBlackWhitePolicyRules(root)
	case "IP_GROUP":
		return decodeIPGroupPolicyRules(root)
	case "PORT_GROUP":
		return decodePortGroupPolicyRules(root)
	default:
		return runtimePolicyRules{}
	}
}

func stringifyPolicyScalar(value any) (string, bool) {
	switch vv := value.(type) {
	case string:
		return vv, true
	case float64:
		return strconv.FormatInt(int64(vv), 10), true
	case json.Number:
		return vv.String(), true
	case int:
		return strconv.Itoa(vv), true
	case int64:
		return strconv.FormatInt(vv, 10), true
	default:
		return "", false
	}
}

func walkPolicyValues(v any, path string, visit func(path string, value any)) {
	switch vv := v.(type) {
	case map[string]any:
		for k, child := range vv {
			key := strings.TrimSpace(k)
			if key == "" {
				continue
			}
			next := key
			if path != "" {
				next = path + "." + key
			}
			walkPolicyValues(child, next, visit)
		}
	case []any:
		for i, child := range vv {
			next := fmt.Sprintf("%s[%d]", path, i)
			walkPolicyValues(child, next, visit)
		}
	default:
		visit(path, vv)
	}
}

func appendPolicyIPString(out *runtimePolicyRules, action, raw string) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return
	}
	if looksLikeCIDR(value) {
		if action == "direct" {
			out.DirectCIDRs = append(out.DirectCIDRs, value)
		} else {
			out.ProxyCIDRs = append(out.ProxyCIDRs, value)
		}
		return
	}
	if singleIPCIDR, ok := normalizeSingleIPCIDR(value); ok {
		if action == "direct" {
			out.DirectCIDRs = append(out.DirectCIDRs, singleIPCIDR)
		} else {
			out.ProxyCIDRs = append(out.ProxyCIDRs, singleIPCIDR)
		}
	}
}

func appendPolicyPortString(out *runtimePolicyRules, action, raw string) {
	value := strings.TrimSpace(raw)
	if !looksLikePortToken(value) {
		return
	}
	if action == "direct" {
		out.DirectPorts = append(out.DirectPorts, value)
	} else {
		out.ProxyPorts = append(out.ProxyPorts, value)
	}
}

func appendPolicyString(out *runtimePolicyRules, action, path, raw string) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return
	}
	if looksLikeCIDR(value) {
		if action == "direct" {
			out.DirectCIDRs = append(out.DirectCIDRs, value)
		} else {
			out.ProxyCIDRs = append(out.ProxyCIDRs, value)
		}
		return
	}
	if singleIPCIDR, ok := normalizeSingleIPCIDR(value); ok {
		if action == "direct" {
			out.DirectCIDRs = append(out.DirectCIDRs, singleIPCIDR)
		} else {
			out.ProxyCIDRs = append(out.ProxyCIDRs, singleIPCIDR)
		}
		return
	}
	if looksLikePortPath(path) && looksLikePortToken(value) {
		if action == "direct" {
			out.DirectPorts = append(out.DirectPorts, value)
		} else {
			out.ProxyPorts = append(out.ProxyPorts, value)
		}
		return
	}
	kind, normalized, ok := classifyDomainPattern(value)
	if !ok {
		return
	}
	switch action {
	case "direct":
		switch kind {
		case "exact":
			out.DirectDomains = append(out.DirectDomains, normalized)
		case "suffix":
			out.DirectDomainSuffixes = append(out.DirectDomainSuffixes, normalized)
		case "keyword":
			out.DirectDomainKeywords = append(out.DirectDomainKeywords, normalized)
		}
	case "proxy":
		switch kind {
		case "exact":
			out.ProxyDomains = append(out.ProxyDomains, normalized)
		case "suffix":
			out.ProxyDomainSuffixes = append(out.ProxyDomainSuffixes, normalized)
		case "keyword":
			out.ProxyDomainKeywords = append(out.ProxyDomainKeywords, normalized)
		}
	}
}

func inferPolicyActionFromPath(path string) string {
	p := strings.ToLower(strings.TrimSpace(path))
	switch {
	case strings.Contains(p, "black"), strings.Contains(p, "deny"), strings.Contains(p, "block"), strings.Contains(p, "direct"), strings.Contains(p, "bypass"):
		return "direct"
	case strings.Contains(p, "white"), strings.Contains(p, "allow"), strings.Contains(p, "proxy"):
		return "proxy"
	default:
		return ""
	}
}

func classifyDomainPattern(raw string) (string, string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.Trim(s, "\"'")
	if s == "" {
		return "", "", false
	}
	if strings.Contains(s, "://") || strings.Contains(s, "/") || strings.Contains(s, "\\") || strings.Contains(s, "@") {
		return "", "", false
	}
	if looksLikePolicyFileReference(s) {
		return "", "", false
	}
	if looksLikeCIDR(s) || looksLikePortToken(s) {
		return "", "", false
	}
	if looksLikeLuaIdentifier(s) {
		return "", "", false
	}
	if strings.HasPrefix(s, "*.") {
		v := normalizeDomainValue(strings.TrimPrefix(s, "*."))
		if v == "" || !strings.Contains(v, ".") {
			return "", "", false
		}
		return "suffix", v, true
	}
	if strings.HasPrefix(s, ".") {
		v := normalizeDomainValue(strings.TrimPrefix(s, "."))
		if v == "" || !strings.Contains(v, ".") {
			return "", "", false
		}
		return "suffix", v, true
	}
	if strings.HasPrefix(s, "*") && strings.HasSuffix(s, "*") && len(strings.Trim(s, "*")) > 0 {
		v := normalizeDomainValue(strings.Trim(s, "*"))
		return "keyword", v, v != ""
	}
	if strings.HasPrefix(s, "*") && strings.Count(s, "*") == 1 {
		v := normalizeDomainValue(strings.TrimPrefix(s, "*"))
		return "keyword", v, v != ""
	}
	if strings.HasSuffix(s, "*") && strings.Count(s, "*") == 1 {
		v := normalizeDomainValue(strings.TrimSuffix(s, "*"))
		return "keyword", v, v != ""
	}
	if strings.Contains(s, "*") {
		v := normalizeDomainValue(strings.ReplaceAll(s, "*", ""))
		return "keyword", v, v != ""
	}
	v := normalizeDomainValue(s)
	if v == "" || !strings.Contains(v, ".") {
		return "", "", false
	}
	return "exact", v, true
}

func normalizeDomainValue(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.Trim(s, "\"'")
	s = strings.TrimSuffix(s, ".")
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	for _, ch := range s {
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '-' || ch == '_' {
			continue
		}
		return ""
	}
	return s
}

// luaBuiltinPrefixes lists Lua standard library table names. A dot-separated
// token whose first segment matches one of these is a Lua expression, not a
// domain name, and must be rejected before it enters the YAML rules.
var luaBuiltinPrefixes = map[string]struct{}{
	"io": {}, "os": {}, "string": {}, "table": {}, "math": {},
	"file": {}, "package": {}, "coroutine": {}, "debug": {},
	"utf8": {}, "bit": {}, "bit32": {}, "jit": {},
}

// looksLikeLuaIdentifier returns true when raw looks like a Lua library call
// (e.g. "io.open", "os.execute") rather than a real DNS domain name.
// It rejects tokens of the form <luaLib>.<identifier> where <identifier>
// contains no further dots and looks like a bare function name.
func looksLikeLuaIdentifier(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	parts := strings.SplitN(s, ".", 2)
	if len(parts) != 2 {
		return false
	}
	prefix, suffix := parts[0], parts[1]
	if _, known := luaBuiltinPrefixes[prefix]; !known {
		return false
	}
	// suffix must not contain another dot (otherwise it could be a real domain
	// like "os.example.com") and must look like a plain identifier.
	if strings.Contains(suffix, ".") {
		return false
	}
	for _, ch := range suffix {
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '_' {
			continue
		}
		return false
	}
	return suffix != ""
}

func looksLikePolicyFileReference(raw string) bool {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.Trim(s, "\"'")
	if s == "" {
		return false
	}
	for _, ext := range []string{".txt", ".json", ".lua", ".yaml", ".yml", ".conf", ".dat", ".list"} {
		if strings.HasSuffix(s, ext) {
			return true
		}
	}
	return false
}

func looksLikeCIDR(raw string) bool {
	s := strings.TrimSpace(raw)
	if strings.Count(s, "/") != 1 {
		return false
	}
	parts := strings.SplitN(s, "/", 2)
	if len(parts) != 2 {
		return false
	}
	if parts[0] == "" || parts[1] == "" {
		return false
	}
	for _, ch := range parts[0] {
		if (ch >= '0' && ch <= '9') || ch == '.' || ch == ':' {
			continue
		}
		return false
	}
	for _, ch := range parts[1] {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

func normalizeSingleIPCIDR(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.Contains(s, "/") {
		return "", false
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return "", false
	}
	if addr.Is4() {
		return addr.String() + "/32", true
	}
	return addr.String() + "/128", true
}

func looksLikePortPath(path string) bool {
	p := strings.ToLower(strings.TrimSpace(path))
	return strings.Contains(p, "port")
}

func looksLikePortToken(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	if strings.Contains(s, ",") {
		return false
	}
	if strings.Contains(s, "-") {
		parts := strings.SplitN(s, "-", 2)
		if len(parts) != 2 {
			return false
		}
		return isDigits(parts[0]) && isDigits(parts[1])
	}
	return isDigits(s)
}

func isDigits(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	for _, ch := range s {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

func normalizeStringList(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		v := strings.TrimSpace(item)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func policyRuleCount(r runtimePolicyRules) int {
	return len(r.DirectDomains) +
		len(r.DirectDomainSuffixes) +
		len(r.DirectDomainKeywords) +
		len(r.DirectCIDRs) +
		len(r.DirectPorts) +
		len(r.ProxyDomains) +
		len(r.ProxyDomainSuffixes) +
		len(r.ProxyDomainKeywords) +
		len(r.ProxyCIDRs) +
		len(r.ProxyPorts) +
		len(r.ScopedRules)
}
