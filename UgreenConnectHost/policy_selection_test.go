package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestPrepareBlackWhitePolicyPayloadExcludesSharedLegacyCatalog(t *testing.T) {
	common := make([]any, 0, legacySharedCatalogMinEntries)
	for i := 0; i < legacySharedCatalogMinEntries; i++ {
		common = append(common, fmt.Sprintf("catalog-%04d.example", i))
	}
	hkBlack := append(append([]any(nil), common...), "www.xiaomi.com", "hk-selected.example")
	usBlack := append(append([]any(nil), common...), "www.baidu.com")
	payload := map[string]any{
		"groups": []any{
			map[string]any{
				"code":            "HK",
				"whiteDomain":     "hk-white-domain.txt",
				"whiteDomainData": []any{"hk-selected-white.example", "www.gov.hk"},
				"blackDomain":     "hk-black-domain.txt",
				"blackDomainData": hkBlack,
			},
			map[string]any{
				"code":            "US",
				"default":         true,
				"whiteDomain":     "us-white-domain.txt",
				"whiteDomainData": []any{"www.google.com"},
				"blackDomain":     "us-black-domain.txt",
				"blackDomainData": usBlack,
			},
		},
	}

	prepared, status, err := prepareBlackWhitePolicyPayload(payload, t.TempDir())
	if err != nil {
		t.Fatalf("prepare payload: %v", err)
	}
	if status.CatalogExcluded != legacySharedCatalogMinEntries {
		t.Fatalf("catalog excluded = %d, want %d", status.CatalogExcluded, legacySharedCatalogMinEntries)
	}
	groups := prepared["groups"].([]any)
	assertPolicyValues(t, groups[0].(map[string]any)["blackDomainData"], "hk-selected.example", "www.xiaomi.com")
	assertPolicyValues(t, groups[1].(map[string]any)["blackDomainData"], "www.baidu.com")
	assertPolicyValues(t, groups[0].(map[string]any)["whiteDomainData"], "hk-selected-white.example", "www.gov.hk")
}

func TestPrepareBlackWhitePolicyPayloadObservedLegacyBundleKeepsOnlySelectionDeltas(t *testing.T) {
	const catalogCount = 14658
	common := make([]any, 0, catalogCount)
	for i := 0; i < catalogCount; i++ {
		common = append(common, fmt.Sprintf("catalog-%05d.example", i))
	}
	hkWhiteDomains := make([]any, 0, 537)
	for i := 0; i < 537; i++ {
		hkWhiteDomains = append(hkWhiteDomains, fmt.Sprintf("hk-white-%03d.example", i))
	}
	hkWhiteIPs := make([]any, 0, 16575)
	for i := 0; i < 16575; i++ {
		hkWhiteIPs = append(hkWhiteIPs, fmt.Sprintf("10.0.%d.%d/32", (i/256)%256, i%256))
	}
	hkBlackDomains := append([]any(nil), common...)
	for i := 0; i < 12; i++ {
		hkBlackDomains = append(hkBlackDomains, fmt.Sprintf("hk-black-%02d.example", i))
	}
	hkBlackIPs := make([]any, 0, 45)
	for i := 1; i <= 45; i++ {
		hkBlackIPs = append(hkBlackIPs, fmt.Sprintf("192.0.2.%d/32", i))
	}
	payload := map[string]any{
		"groups": []any{
			map[string]any{
				"code":            "HK",
				"whiteDomainData": hkWhiteDomains,
				"whiteIpData":     hkWhiteIPs,
				"blackDomainData": hkBlackDomains,
				"blackIpData":     hkBlackIPs,
			},
			map[string]any{
				"code":            "US",
				"default":         true,
				"whiteDomainData": []any{"www.google.com"},
				"blackDomainData": append(append([]any(nil), common...), "us-black-only.example"),
			},
		},
	}

	prepared, status, err := prepareBlackWhitePolicyPayload(payload, t.TempDir())
	if err != nil {
		t.Fatalf("prepare observed payload: %v", err)
	}
	if status.CatalogExcluded != catalogCount {
		t.Fatalf("catalog excluded = %d, want %d", status.CatalogExcluded, catalogCount)
	}
	if status.SuppressedLegacyIPRules != 16575+45 {
		t.Fatalf("suppressed IP rules = %d, want %d", status.SuppressedLegacyIPRules, 16575+45)
	}
	groups := prepared["groups"].([]any)
	hk := groups[0].(map[string]any)
	us := groups[1].(map[string]any)
	assertPolicyValueCount(t, hk["whiteDomainData"], 537)
	assertPolicyValueCount(t, hk["blackDomainData"], 12)
	assertPolicyValueCount(t, hk["whiteIpData"], 0)
	assertPolicyValueCount(t, hk["blackIpData"], 0)
	assertPolicyValueCount(t, us["whiteDomainData"], 1)
	assertPolicyValueCount(t, us["blackDomainData"], 1)
}

func TestPrepareBlackWhitePolicyPayloadRequiresExplicitIPSelectionForLargeLegacyBundle(t *testing.T) {
	whiteIPs := make([]any, 0, legacyAmbiguousIPBundleMinEntries)
	for i := 0; i < legacyAmbiguousIPBundleMinEntries; i++ {
		whiteIPs = append(whiteIPs, fmt.Sprintf("10.%d.%d.0/24", (i/256)%256, i%256))
	}
	payload := map[string]any{
		"groups": []any{map[string]any{
			"code":        "HK",
			"whiteIp":     "hk-white-ip.txt",
			"whiteIpData": whiteIPs,
			"blackIp":     "hk-black-ip.txt",
			"blackIpData": []any{"203.0.113.7", "203.0.113.8"},
		}},
	}

	prepared, status, err := prepareBlackWhitePolicyPayload(payload, t.TempDir())
	if err != nil {
		t.Fatalf("prepare payload: %v", err)
	}
	group := prepared["groups"].([]any)[0].(map[string]any)
	if group["whiteIp"] != "" || group["blackIp"] != "" {
		t.Fatalf("ambiguous legacy IP refs survived: white=%v black=%v", group["whiteIp"], group["blackIp"])
	}
	if len(policyScalarValues(group["whiteIpData"])) != 0 || len(policyScalarValues(group["blackIpData"])) != 0 {
		t.Fatalf("ambiguous legacy IP data survived: white=%v black=%v", group["whiteIpData"], group["blackIpData"])
	}
	if status.SuppressedLegacyIPRules != legacyAmbiguousIPBundleMinEntries+2 {
		t.Fatalf("suppressed IP rules = %d, want %d", status.SuppressedLegacyIPRules, legacyAmbiguousIPBundleMinEntries+2)
	}
}

func TestPrepareBlackWhitePolicyPayloadRejectsAmbiguousLargeLegacyDomainBundle(t *testing.T) {
	blackDomains := make([]any, 0, legacySharedCatalogMinEntries)
	for i := 0; i < legacySharedCatalogMinEntries; i++ {
		blackDomains = append(blackDomains, fmt.Sprintf("ambiguous-%04d.example", i))
	}
	payload := map[string]any{
		"groups": []any{map[string]any{
			"code":            "US",
			"default":         true,
			"blackDomain":     "us-black-domain.txt",
			"blackDomainData": blackDomains,
		}},
	}

	_, _, err := prepareBlackWhitePolicyPayload(payload, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "selection metadata required") {
		t.Fatalf("prepare error = %v, want selection metadata required", err)
	}
}

func TestPrepareBlackWhitePolicyForModeIgnoresAmbiguousBusinessPolicyInMode0(t *testing.T) {
	blackDomains := make([]any, 0, 4745)
	for i := 0; i < cap(blackDomains); i++ {
		blackDomains = append(blackDomains, fmt.Sprintf("candidate-%04d.example", i))
	}
	payload := map[string]any{
		"mode": accModeFullTunnel,
		"groups": []any{map[string]any{
			"code":            "US",
			"default":         true,
			"exportList":      []any{"exit-us"},
			"blackDomain":     "717171-black-domain.txt",
			"blackDomainData": blackDomains,
		}},
	}

	prepared, status, ignored, err := prepareBlackWhitePolicyForMode(payload, t.TempDir())
	if err != nil {
		t.Fatalf("prepare Mode 0 payload: %v", err)
	}
	if !ignored {
		t.Fatal("Mode 0 business policy was not ignored")
	}
	if status.Source != mode0PolicyRenderReason {
		t.Fatalf("source = %q, want %q", status.Source, mode0PolicyRenderReason)
	}
	if got := len(policyScalarValues(prepared["groups"].([]any)[0].(map[string]any)["blackDomainData"])); got != len(blackDomains) {
		t.Fatalf("cached candidate count = %d, want %d", got, len(blackDomains))
	}
}

func TestPrepareBlackWhitePolicyForModeKeepsSelectionValidationInMode2(t *testing.T) {
	blackDomains := make([]any, 0, legacySharedCatalogMinEntries)
	for i := 0; i < cap(blackDomains); i++ {
		blackDomains = append(blackDomains, fmt.Sprintf("candidate-%04d.example", i))
	}
	payload := map[string]any{
		"mode": accModeTargeted,
		"groups": []any{map[string]any{
			"code":            "US",
			"default":         true,
			"blackDomainData": blackDomains,
		}},
	}

	_, _, ignored, err := prepareBlackWhitePolicyForMode(payload, t.TempDir())
	if ignored {
		t.Fatal("Mode 2 business policy was incorrectly ignored")
	}
	if err == nil || !strings.Contains(err.Error(), "selection metadata required") {
		t.Fatalf("prepare error = %v, want selection metadata required", err)
	}
}

func TestPrepareBlackWhitePolicyPayloadV2KeepsOnlyExplicitSelections(t *testing.T) {
	payload := map[string]any{
		"schemaVersion": 2,
		"groups": []any{map[string]any{
			"code": "HK",
			"selection": map[string]any{
				"whiteDomainTags":    []any{"cloud-domain"},
				"blackDomainTags":    []any{"blocked-domain"},
				"whiteIpTags":        []any{},
				"blackIpTags":        []any{},
				"manualWhiteDomains": []any{"www.gov.hk"},
			},
			"whiteDomain":     "candidate-domain-library.txt",
			"whiteDomainData": []any{"unselected.example"},
			"whiteIp":         "candidate-ip-library.txt",
			"whiteIpData":     []any{"10.0.0.0/8"},
			"effective": map[string]any{
				"whiteDomainRef":  "effective-white-domain.txt",
				"whiteDomainData": []any{"selected.example"},
				"blackDomainRef":  "effective-black-domain.txt",
				"blackDomainData": []any{"blocked.example"},
				"whiteIpRef":      "must-not-be-used.txt",
				"whiteIpData":     []any{"192.0.2.0/24"},
			},
		}},
	}

	prepared, status, err := prepareBlackWhitePolicyPayload(payload, t.TempDir())
	if err != nil {
		t.Fatalf("prepare payload: %v", err)
	}
	if status.Source != policySelectionSourceV2 {
		t.Fatalf("source = %q, want %q", status.Source, policySelectionSourceV2)
	}
	group := prepared["groups"].([]any)[0].(map[string]any)
	assertPolicyValues(t, group["whiteDomainData"], "selected.example", "www.gov.hk")
	assertPolicyValues(t, group["blackDomainData"], "blocked.example")
	if group["whiteIp"] != "" || len(policyScalarValues(group["whiteIpData"])) != 0 {
		t.Fatalf("unselected v2 IP policy survived: ref=%v data=%v", group["whiteIp"], group["whiteIpData"])
	}

	req, ok := toEdgeAccConfig(prepared)
	if !ok || req.SchemaVersion != 2 || len(req.Groups) != 1 || req.Groups[0].Selection == nil {
		t.Fatalf("v2 selection metadata was not preserved in ACC cache model: ok=%t req=%+v", ok, req)
	}
	if got := req.Groups[0].Selection.WhiteDomainTags; len(got) != 1 || got[0] != "cloud-domain" {
		t.Fatalf("persisted white domain tags = %v", got)
	}
	if req.SelectionNormalization == nil || req.SelectionNormalization.Source != policySelectionSourceV2 {
		t.Fatalf("selection normalization = %+v", req.SelectionNormalization)
	}
}

func TestPromoteV2EffectivePolicyRefsClearsCandidateInlineData(t *testing.T) {
	payload := map[string]any{
		"schemaVersion": 2,
		"groups": []any{map[string]any{
			"code": "HK",
			"selection": map[string]any{
				"whiteDomainTags": []any{"google-new"},
			},
			"whiteDomain":     "candidate-domain-library.txt",
			"whiteDomainData": []any{"unselected.example"},
			"effective": map[string]any{
				"whiteDomainRef": "effective-white-domain.txt",
			},
		}},
	}

	promoted := promoteV2EffectivePolicyRefs(payload)
	group := promoted["groups"].([]any)[0].(map[string]any)
	if got := firstStringValue(group["whiteDomain"]); got != "effective-white-domain.txt" {
		t.Fatalf("promoted white-domain ref = %q", got)
	}
	if got := policyScalarValues(group["whiteDomainData"]); len(got) != 0 {
		t.Fatalf("candidate inline data survived promotion: %v", got)
	}
}

func TestPrepareBlackWhitePolicyPayloadV2RejectsMissingTagExpansionEvenWithManualValues(t *testing.T) {
	payload := map[string]any{
		"schemaVersion": 2,
		"groups": []any{map[string]any{
			"code": "HK",
			"selection": map[string]any{
				"whiteDomainTags":    []any{"google-new"},
				"manualWhiteDomains": []any{"www.gov.hk"},
			},
			"effective": map[string]any{},
		}},
	}

	_, _, err := prepareBlackWhitePolicyPayload(payload, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "selected white-domain tags without effective data") {
		t.Fatalf("prepare error = %v, want missing tag expansion error", err)
	}
}

func assertPolicyValues(t *testing.T, raw any, want ...string) {
	t.Helper()
	got := policyScalarValues(raw)
	if len(got) != len(want) {
		t.Fatalf("policy values = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("policy values = %v, want %v", got, want)
		}
	}
}

func assertPolicyValueCount(t *testing.T, raw any, want int) {
	t.Helper()
	if got := len(policyScalarValues(raw)); got != want {
		t.Fatalf("policy value count = %d, want %d", got, want)
	}
}
