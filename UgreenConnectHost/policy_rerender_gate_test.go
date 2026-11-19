package main

import (
	"testing"
)

func TestTriggerPolicyRuleReRenderIfNeededDefersWhenRouteTablePending(t *testing.T) {
	s := &supervisor{
		connState:     "CONNECTED_CONTROL",
		connErrorCode: "ROUTE_TABLE_PENDING",
	}

	if err := s.triggerPolicyRuleReRenderIfNeeded("hostname-message-pull"); err != nil {
		t.Fatalf("triggerPolicyRuleReRenderIfNeeded returned err = %v, want nil", err)
	}
}

func TestTriggerPolicyRuleReRenderIfNeededAppliesWhenConnected(t *testing.T) {
	s := &supervisor{
		connState: "CONNECTED",
	}
	s.routeResolver = &routeResolver{s: s, accConfig: edgeAccConfigUpdate{Mode: accModeFull}}

	if err := s.triggerPolicyRuleReRenderIfNeeded("hostname-message-pull"); err != nil {
		t.Fatalf("triggerPolicyRuleReRenderIfNeeded returned err = %v, want nil", err)
	}

	s.mu.Lock()
	timer := s.scheduledDataPlaneTimer
	source := s.scheduledDataPlaneSource
	s.mu.Unlock()

	if timer == nil {
		t.Fatal("expected scheduled data-plane timer")
	}
	if source != "hostname-message-pull" {
		t.Fatalf("scheduled source = %q, want hostname-message-pull", source)
	}
	timer.Stop()
}

func TestTriggerPolicyRuleReRenderIfNeededCachesWithoutReloadInMode0(t *testing.T) {
	s := &supervisor{connState: "CONNECTED"}
	s.routeResolver = &routeResolver{s: s, accConfig: edgeAccConfigUpdate{Mode: accModeFullTunnel}}

	if err := s.triggerPolicyRuleReRenderIfNeeded("black_white-message-pull"); err != nil {
		t.Fatalf("triggerPolicyRuleReRenderIfNeeded returned err = %v, want nil", err)
	}

	s.mu.Lock()
	timer := s.scheduledDataPlaneTimer
	s.mu.Unlock()
	if timer != nil {
		timer.Stop()
		t.Fatal("Mode 0 policy update scheduled a data-plane reload")
	}
}

func TestComputeDataPlaneApplyKeyForCurrentModeIgnoresMode0PolicyChanges(t *testing.T) {
	links := map[string]any{"Links": []any{map[string]any{"RemoteIp": "203.0.113.10"}}}

	withoutPolicy := computeDataPlaneApplyKeyForMode(accModeFullTunnel, links, nil, runtimePolicyRules{}, runtimeDNSOverride{}, "19.13.0")
	withPolicy := computeDataPlaneApplyKeyForMode(accModeFullTunnel, links, nil, runtimePolicyRules{
		DirectDomains: []string{"blocked.example.com"},
		ProxyDomains:  []string{"accelerated.example.com"},
	}, runtimeDNSOverride{}, "19.13.0")
	if withoutPolicy != withPolicy {
		t.Fatal("Mode 0 data-plane apply key changed for ignored business policy")
	}

	withoutPolicy = computeDataPlaneApplyKeyForMode(accModeFull, links, nil, runtimePolicyRules{}, runtimeDNSOverride{}, "19.13.0")
	withPolicy = computeDataPlaneApplyKeyForMode(accModeFull, links, nil, runtimePolicyRules{
		ProxyDomains: []string{"accelerated.example.com"},
	}, runtimeDNSOverride{}, "19.13.0")
	if withoutPolicy == withPolicy {
		t.Fatal("Mode 1 data-plane apply key ignored an effective business policy change")
	}

	accWithOldPolicyRefs := map[string]any{
		"mode": accModeFullTunnel,
		"groups": []any{map[string]any{
			"code":        "US",
			"default":     true,
			"exportList":  []any{"exit-us"},
			"whiteDomain": "white-v1.txt",
			"blackDomain": "black-v1.txt",
		}},
	}
	accWithNewPolicyRefs := map[string]any{
		"mode": accModeFullTunnel,
		"groups": []any{map[string]any{
			"code":        "US",
			"default":     true,
			"exportList":  []any{"exit-us"},
			"whiteDomain": "white-v2.txt",
			"blackDomain": "black-v2.txt",
		}},
	}
	oldKey := computeDataPlaneApplyKeyForMode(accModeFullTunnel, links, accWithOldPolicyRefs, runtimePolicyRules{}, runtimeDNSOverride{}, "19.13.0")
	newKey := computeDataPlaneApplyKeyForMode(accModeFullTunnel, links, accWithNewPolicyRefs, runtimePolicyRules{}, runtimeDNSOverride{}, "19.13.0")
	if oldKey != newKey {
		t.Fatal("Mode 0 data-plane apply key changed for policy references embedded in ACC groups")
	}

	oldKey = computeDataPlaneApplyKeyForMode(accModeFull, links, accWithOldPolicyRefs, runtimePolicyRules{}, runtimeDNSOverride{}, "19.13.0")
	newKey = computeDataPlaneApplyKeyForMode(accModeFull, links, accWithNewPolicyRefs, runtimePolicyRules{}, runtimeDNSOverride{}, "19.13.0")
	if oldKey == newKey {
		t.Fatal("Mode 1 data-plane apply key ignored policy references embedded in ACC groups")
	}
}

func TestShouldCacheMode0PolicyOnlyACCUpdateWithoutDataPlaneApply(t *testing.T) {
	current := edgeAccConfigUpdate{
		Mode: accModeFullTunnel,
		Groups: []edgeAccGroup{{
			Code:        "US",
			Default:     true,
			ExportList:  []string{"exit-us"},
			WhiteDomain: "white-v1.txt",
			BlackDomain: "black-v1.txt",
		}},
	}
	next := current
	next.Groups = append([]edgeAccGroup(nil), current.Groups...)
	next.Groups[0].WhiteDomain = "white-v2.txt"
	next.Groups[0].BlackDomain = "black-v2.txt"

	if !shouldCacheMode0PolicyOnlyACCUpdate("CONNECTED", "applied-key", current, next) {
		t.Fatal("connected Mode 0 policy-only ACC update should be cached without data-plane apply")
	}
	if shouldCacheMode0PolicyOnlyACCUpdate("CONNECTED_CONTROL", "applied-key", current, next) {
		t.Fatal("initial Mode 0 connection must still apply its data plane")
	}
	if shouldCacheMode0PolicyOnlyACCUpdate("CONNECTED", "", current, next) {
		t.Fatal("Mode 0 without an applied data-plane key must not skip apply")
	}

	next.Groups[0].ExportList = []string{"exit-us-2"}
	if shouldCacheMode0PolicyOnlyACCUpdate("CONNECTED", "applied-key", current, next) {
		t.Fatal("Mode 0 exit topology change must trigger data-plane apply")
	}
}
