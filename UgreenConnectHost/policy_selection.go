package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	legacySharedCatalogMinEntries      = 1024
	legacySharedCatalogMinCoverage     = 0.80
	legacyAmbiguousIPBundleMinEntries  = 4096
	policySelectionSourceV2            = "selection-manifest-v2"
	policySelectionSourceLegacy        = "legacy-effective-files"
	policySelectionSourceLegacyCatalog = "legacy-shared-catalog-filter"
)

type blackWhitePolicyPreparationStatus struct {
	Source                  string `json:"source"`
	CatalogExcluded         int    `json:"catalogExcluded"`
	SuppressedLegacyIPRules int    `json:"suppressedLegacyIpRules"`
}

// prepareBlackWhitePolicyForMode separates ACC topology from business-policy
// validation. Mode 0 does not consume business black/white rules, so an old or
// candidate-only policy bundle must not prevent the full-tunnel topology from
// being applied. Other modes retain the strict selection contract.
func prepareBlackWhitePolicyForMode(payload map[string]any, runtimeDir string) (map[string]any, blackWhitePolicyPreparationStatus, bool, error) {
	if payload == nil {
		return nil, blackWhitePolicyPreparationStatus{}, false, fmt.Errorf("black-white payload missing")
	}
	if acc, _, found := extractAccConfigAdvanced(payload); found && normalizeAccMode(acc.Mode) == accModeFullTunnel {
		return cloneMapAny(payload), blackWhitePolicyPreparationStatus{Source: mode0PolicyRenderReason}, true, nil
	}
	prepared, status, err := prepareBlackWhitePolicyPayload(payload, runtimeDir)
	return prepared, status, false, err
}

func (s blackWhitePolicyPreparationStatus) policySources() []policyRuleSourceStatus {
	var out []policyRuleSourceStatus
	if s.CatalogExcluded > 0 {
		out = append(out, policyRuleSourceStatus{
			Source:       "candidate-domain-catalog",
			Scope:        "global",
			Action:       "catalog",
			Loaded:       s.CatalogExcluded,
			RenderReason: "candidate-catalog-excluded",
		})
	}
	if s.SuppressedLegacyIPRules > 0 {
		out = append(out, policyRuleSourceStatus{
			Source:       "legacy-ip-bundle",
			Scope:        "global",
			Action:       "policy",
			Loaded:       s.SuppressedLegacyIPRules,
			RenderReason: "ip-selection-metadata-missing",
		})
	}
	return out
}

// promoteV2EffectivePolicyRefs converts the v2 wire shape into the canonical
// file-reference fields understood by the archive reader. Candidate-library
// references are deliberately replaced rather than merged.
func promoteV2EffectivePolicyRefs(payload map[string]any) map[string]any {
	if blackWhiteSchemaVersion(payload) < 2 {
		return payload
	}
	groups, _ := payload["groups"].([]any)
	if len(groups) == 0 {
		return payload
	}
	clone := cloneMapAny(payload)
	promoted := make([]any, 0, len(groups))
	for _, raw := range groups {
		group, ok := raw.(map[string]any)
		if !ok {
			promoted = append(promoted, raw)
			continue
		}
		copyGroup := cloneMapAny(group)
		effective, _ := group["effective"].(map[string]any)
		selection, _ := group["selection"].(map[string]any)
		for _, field := range policySelectionFields() {
			if !selectionHasIntent(selection, field) {
				copyGroup[field.refKey] = ""
				copyGroup[field.dataKey] = []any{}
				continue
			}
			copyGroup[field.refKey] = firstStringValue(effective[field.effectiveRefKey])
			copyGroup[field.dataKey] = []any{}
			if data, exists := effective[field.effectiveDataKey]; exists {
				copyGroup[field.dataKey] = data
			}
		}
		promoted = append(promoted, copyGroup)
	}
	clone["groups"] = promoted
	return clone
}

func prepareBlackWhitePolicyPayload(payload map[string]any, runtimeDir string) (map[string]any, blackWhitePolicyPreparationStatus, error) {
	if payload == nil {
		return nil, blackWhitePolicyPreparationStatus{}, fmt.Errorf("black-white payload missing")
	}
	payload = promoteV2EffectivePolicyRefs(payload)
	groups, _ := payload["groups"].([]any)
	if len(groups) == 0 {
		return payload, blackWhitePolicyPreparationStatus{}, nil
	}

	prepared := cloneMapAny(payload)
	preparedGroups := make([]any, 0, len(groups))
	for _, raw := range groups {
		if group, ok := raw.(map[string]any); ok {
			preparedGroups = append(preparedGroups, cloneMapAny(group))
		} else {
			preparedGroups = append(preparedGroups, raw)
		}
	}
	prepared["groups"] = preparedGroups

	status := blackWhitePolicyPreparationStatus{Source: policySelectionSourceLegacy}
	if blackWhiteSchemaVersion(prepared) >= 2 {
		status.Source = policySelectionSourceV2
		for i, raw := range preparedGroups {
			group, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			selection, ok := group["selection"].(map[string]any)
			if !ok {
				return nil, status, fmt.Errorf("groups[%d] missing v2 selection manifest", i)
			}
			for _, field := range policySelectionFields() {
				effectiveValues := policyScalarValues(group[field.dataKey])
				if !selectionHasIntent(selection, field) {
					group[field.dataKey] = []any{}
					continue
				}
				if selectionHasTagIntent(selection, field) && len(effectiveValues) == 0 {
					return nil, status, fmt.Errorf("groups[%d] selected %s tags without effective data", i, field.name)
				}
				values := append(effectiveValues, policyScalarValues(selection[field.manualKey])...)
				group[field.dataKey] = stringSliceToAny(normalizePreparedPolicyValues(field.valueType, values))
			}
		}
	} else {
		catalog := inferLegacySharedDomainCatalog(preparedGroups)
		if len(catalog) > 0 {
			status.Source = policySelectionSourceLegacyCatalog
			status.CatalogExcluded = len(catalog)
			for _, raw := range preparedGroups {
				group, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				group["blackDomainData"] = stringSliceToAny(removeDomainCatalogValues(policyScalarValues(group["blackDomainData"]), catalog))
			}
		} else {
			for i, raw := range preparedGroups {
				group, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				count := len(policyScalarValues(group["blackDomainData"]))
				if count >= legacySharedCatalogMinEntries {
					return nil, status, fmt.Errorf("groups[%d] legacy black-domain bundle has %d entries; selection metadata required", i, count)
				}
			}
		}
		for _, raw := range preparedGroups {
			group, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			whiteIPs := policyScalarValues(group["whiteIpData"])
			blackIPs := policyScalarValues(group["blackIpData"])
			if len(whiteIPs)+len(blackIPs) >= legacyAmbiguousIPBundleMinEntries {
				status.SuppressedLegacyIPRules += len(whiteIPs) + len(blackIPs)
				group["whiteIp"] = ""
				group["blackIp"] = ""
				group["whiteIpData"] = []any{}
				group["blackIpData"] = []any{}
			}
		}
	}

	for i, raw := range preparedGroups {
		group, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		code := normalizeExitCode(firstStringValue(group["code"], group["name"]))
		if code == "" {
			code = fmt.Sprintf("GROUP_%d", i)
		}
		for _, field := range policySelectionFields() {
			values := normalizePreparedPolicyValues(field.valueType, policyScalarValues(group[field.dataKey]))
			ref, err := persistEffectivePolicyValues(runtimeDir, code, field.name, values)
			if err != nil {
				return nil, status, err
			}
			group[field.refKey] = ref
			group[field.dataKey] = stringSliceToAny(values)
		}
	}
	prepared["selectionNormalization"] = map[string]any{
		"source":                  status.Source,
		"catalogExcluded":         status.CatalogExcluded,
		"suppressedLegacyIpRules": status.SuppressedLegacyIPRules,
	}
	return prepared, status, nil
}

type policySelectionField struct {
	name             string
	valueType        string
	refKey           string
	dataKey          string
	tagsKey          string
	manualKey        string
	effectiveRefKey  string
	effectiveDataKey string
}

func policySelectionFields() []policySelectionField {
	return []policySelectionField{
		{name: "white-domain", valueType: "domain", refKey: "whiteDomain", dataKey: "whiteDomainData", tagsKey: "whiteDomainTags", manualKey: "manualWhiteDomains", effectiveRefKey: "whiteDomainRef", effectiveDataKey: "whiteDomainData"},
		{name: "black-domain", valueType: "domain", refKey: "blackDomain", dataKey: "blackDomainData", tagsKey: "blackDomainTags", manualKey: "manualBlackDomains", effectiveRefKey: "blackDomainRef", effectiveDataKey: "blackDomainData"},
		{name: "white-ip", valueType: "ip", refKey: "whiteIp", dataKey: "whiteIpData", tagsKey: "whiteIpTags", manualKey: "manualWhiteIPs", effectiveRefKey: "whiteIpRef", effectiveDataKey: "whiteIpData"},
		{name: "black-ip", valueType: "ip", refKey: "blackIp", dataKey: "blackIpData", tagsKey: "blackIpTags", manualKey: "manualBlackIPs", effectiveRefKey: "blackIpRef", effectiveDataKey: "blackIpData"},
		{name: "white-port", valueType: "port", refKey: "whitePort", dataKey: "whitePortData", tagsKey: "whitePortTags", manualKey: "manualWhitePorts", effectiveRefKey: "whitePortRef", effectiveDataKey: "whitePortData"},
		{name: "black-port", valueType: "port", refKey: "blackPort", dataKey: "blackPortData", tagsKey: "blackPortTags", manualKey: "manualBlackPorts", effectiveRefKey: "blackPortRef", effectiveDataKey: "blackPortData"},
	}
}

func selectionHasIntent(selection map[string]any, field policySelectionField) bool {
	return selectionHasTagIntent(selection, field) || len(policyScalarValues(selection[field.manualKey])) > 0
}

func selectionHasTagIntent(selection map[string]any, field policySelectionField) bool {
	return len(policyScalarValues(selection[field.tagsKey])) > 0
}

func blackWhiteSchemaVersion(payload map[string]any) int {
	if payload == nil {
		return 0
	}
	switch value := payload["schemaVersion"].(type) {
	case int:
		return value
	case int64:
		return int(value)
	case float64:
		return int(value)
	case jsonNumberLike:
		parsed, _ := strconv.Atoi(value.String())
		return parsed
	case string:
		parsed, _ := strconv.Atoi(strings.TrimSpace(value))
		return parsed
	default:
		return 0
	}
}

type jsonNumberLike interface {
	String() string
}

func inferLegacySharedDomainCatalog(groups []any) map[string]struct{} {
	var sets []map[string]struct{}
	var counts []int
	for _, raw := range groups {
		group, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		values := policyScalarValues(group["blackDomainData"])
		if len(values) == 0 {
			continue
		}
		set := make(map[string]struct{}, len(values))
		for _, value := range values {
			if key := normalizedDomainCatalogKey(value); key != "" {
				set[key] = struct{}{}
			}
		}
		if len(set) > 0 {
			sets = append(sets, set)
			counts = append(counts, len(set))
		}
	}
	if len(sets) < 2 {
		return nil
	}
	intersection := make(map[string]struct{}, len(sets[0]))
	for key := range sets[0] {
		intersection[key] = struct{}{}
	}
	for _, set := range sets[1:] {
		for key := range intersection {
			if _, exists := set[key]; !exists {
				delete(intersection, key)
			}
		}
	}
	if len(intersection) < legacySharedCatalogMinEntries {
		return nil
	}
	for _, count := range counts {
		if count == 0 || float64(len(intersection))/float64(count) < legacySharedCatalogMinCoverage {
			return nil
		}
	}
	return intersection
}

func removeDomainCatalogValues(values []string, catalog map[string]struct{}) []string {
	if len(catalog) == 0 {
		return normalizePreparedPolicyValues("domain", values)
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if _, excluded := catalog[normalizedDomainCatalogKey(value)]; excluded {
			continue
		}
		out = append(out, value)
	}
	return normalizePreparedPolicyValues("domain", out)
}

func normalizedDomainCatalogKey(value string) string {
	kind, normalized, ok := classifyDomainPattern(value)
	if !ok {
		return ""
	}
	return kind + "\x00" + normalized
}

func normalizePreparedPolicyValues(valueType string, values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		normalized := value
		switch valueType {
		case "domain":
			kind, item, ok := classifyDomainPattern(value)
			if !ok {
				continue
			}
			switch kind {
			case "suffix":
				normalized = "*." + item
			case "keyword":
				normalized = "*" + item + "*"
			default:
				normalized = item
			}
		case "ip":
			prefix, ok := parsePolicyPrefix(value)
			if !ok {
				continue
			}
			normalized = prefix.String()
		case "port":
			if !looksLikePortToken(value) {
				continue
			}
		}
		key := strings.ToLower(normalized)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, normalized)
	}
	sort.Strings(out)
	return out
}

func persistEffectivePolicyValues(runtimeDir, code, name string, values []string) (string, error) {
	if len(values) == 0 {
		return "", nil
	}
	runtimeDir = strings.TrimSpace(runtimeDir)
	if runtimeDir == "" {
		return "", fmt.Errorf("persist effective policy %s: runtime directory missing", name)
	}
	content := []byte(strings.Join(values, "\n") + "\n")
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	dir := filepath.Join(runtimeDir, "policy-groups")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create effective policy directory: %w", err)
	}
	fileName := fmt.Sprintf("sc-%s-%s-%s.txt", sanitizePolicyFilePart(code), sanitizePolicyFilePart(name), digest[:16])
	path := filepath.Join(dir, fileName)
	if current, err := os.ReadFile(path); err == nil && string(current) == string(content) {
		return path, nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, content, 0o644); err != nil {
		return "", fmt.Errorf("write effective policy %s: %w", name, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		if current, readErr := os.ReadFile(path); readErr != nil || string(current) != string(content) {
			return "", fmt.Errorf("publish effective policy %s: %w", name, err)
		}
	}
	return path, nil
}

func sanitizePolicyFilePart(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var b strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
			continue
		}
		b.WriteByte('-')
	}
	value = strings.Trim(b.String(), "-")
	if value == "" {
		return "policy"
	}
	return value
}
