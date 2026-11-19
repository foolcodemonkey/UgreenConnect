package main

import (
	"path/filepath"
	"testing"
	"time"
)

func TestEvaluateConnectionSnapshotHit(t *testing.T) {
	now := time.Now()
	s := &supervisor{
		cfg:              config{snNELCacheTTL: 5 * time.Minute},
		registeredSerial: "serial-1",
		localSN:          "local-1",
		cloudSN:          "serial-1",
		lastLinksPayload: map[string]any{
			"Links": []any{map[string]any{"name": "nc"}},
		},
		lastLinksPayloadAt:      now,
		lastLinksPayloadType:    "connect-prewarm",
		lastAccPayloadAt:        now,
		lastNELRaw:              "19.13.0",
		lastNELRawAt:            now,
		lastConnectionWarmupAt:  now,
		lastWarmupPendingReason: "no_export_sn_from_acc",
	}
	r := &routeResolver{
		s: s,
		accConfig: edgeAccConfigUpdate{
			Groups: []edgeAccGroup{{Code: "HK", ExportList: []string{"sn-1"}, Default: true}},
		},
		vnetConfig: edgeVNetIPUpdate{
			ExportEdge: []edgeVNetIPExport{{Serial: "sn-1", Code: "HK"}},
		},
		lastGoodRoutes: map[string]persistedACCRouteState{
			"sn-1": {
				RegisteredSerial: "serial-1",
				SN:               "sn-1",
				NEL:              "19.13.0",
				Route40:          19923152,
				RouteLabel:       19923152,
				RouteSource:      "acc-route-cache",
				UpdatedAt:        now,
			},
		},
		snNELCache:     make(map[string]snNELCacheEntry),
		accRouteStates: make(map[string]accRouteState),
		selectedAccSN:  "sn-1",
		selectedAccAt:  now,
	}
	s.routeResolver = r

	payload, localNEL, target, _, ok := s.evaluateConnectionSnapshot("serial-1")
	if !ok {
		t.Fatal("expected memory snapshot hit")
	}
	if payload == nil || !hasSaseLinks(payload) {
		t.Fatalf("expected links payload, got %v", payload)
	}
	if localNEL != "19.13.0" {
		t.Fatalf("unexpected local NEL: %q", localNEL)
	}
	if target == nil || target.SN != "sn-1" || target.Route40 != 19923152 {
		t.Fatalf("unexpected route target: %+v", target)
	}
}

func TestEvaluateConnectionSnapshotMissWhenLocalNELMissing(t *testing.T) {
	now := time.Now()
	s := &supervisor{
		cfg:              config{snNELCacheTTL: 5 * time.Minute},
		registeredSerial: "serial-1",
		localSN:          "local-1",
		cloudSN:          "serial-1",
		lastLinksPayload: map[string]any{
			"Links": []any{map[string]any{"name": "nc"}},
		},
		lastLinksPayloadAt:     now,
		lastConnectionWarmupAt: now,
	}
	r := &routeResolver{
		s: s,
		accConfig: edgeAccConfigUpdate{
			Groups: []edgeAccGroup{{Code: "HK", ExportList: []string{"sn-1"}, Default: true}},
		},
		vnetConfig: edgeVNetIPUpdate{
			ExportEdge: []edgeVNetIPExport{{Serial: "sn-1", Code: "HK"}},
		},
		lastGoodRoutes: map[string]persistedACCRouteState{
			"sn-1": {
				RegisteredSerial: "serial-1",
				SN:               "sn-1",
				NEL:              "19.13.0",
				Route40:          19923152,
				RouteLabel:       19923152,
				RouteSource:      "acc-route-cache",
				UpdatedAt:        now,
			},
		},
		snNELCache:     make(map[string]snNELCacheEntry),
		accRouteStates: make(map[string]accRouteState),
		selectedAccSN:  "sn-1",
		selectedAccAt:  now,
	}
	s.routeResolver = r

	if _, _, _, _, ok := s.evaluateConnectionSnapshot("serial-1"); ok {
		t.Fatal("expected memory snapshot miss when local NEL is missing")
	}
}

func TestExportPrimaryRouteSnapshotFallsBackToSNNELCache(t *testing.T) {
	now := time.Now()
	s := &supervisor{
		cfg:              config{snNELCacheTTL: 5 * time.Minute},
		registeredSerial: "serial-1",
	}
	r := &routeResolver{
		s: s,
		accConfig: edgeAccConfigUpdate{
			Groups: []edgeAccGroup{{Code: "HK", ExportList: []string{"sn-1"}, Default: true}},
		},
		vnetConfig: edgeVNetIPUpdate{
			ExportEdge: []edgeVNetIPExport{{Serial: "sn-1", Code: "HK"}},
		},
		snNELCache: map[string]snNELCacheEntry{
			"sn-1": {
				NELs:      []string{"19.13.0"},
				UpdatedAt: now,
				ExpiresAt: now.Add(5 * time.Minute),
			},
		},
		lastGoodRoutes: make(map[string]persistedACCRouteState),
		accRouteStates: make(map[string]accRouteState),
	}

	target, ok := r.ExportPrimaryRouteSnapshot()
	if !ok {
		t.Fatal("expected primary route snapshot from sn->nel cache")
	}
	if target == nil || target.Source != "sn-nel-cache" || target.Route40 == 0 {
		t.Fatalf("unexpected target: %+v", target)
	}
}

func TestLocalNELRuntimeCacheRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store := newRuntimeCacheStore(filepath.Join(dir, "runtime-cache.json"))
	s := &supervisor{runtimeCache: store}

	s.saveLocalNELToRuntimeCache("serial-1", "19.13.0", "unit-test")

	got, _, ok := s.loadLocalNELFromRuntimeCache("serial-1")
	if !ok {
		t.Fatal("expected runtime cache local NEL hit")
	}
	if got != "19.13.0" {
		t.Fatalf("unexpected local NEL: %q", got)
	}
	if got := s.currentLocalNELRaw(); got != "19.13.0" {
		t.Fatalf("expected runtime cache save to update in-memory local NEL, got %q", got)
	}
}

func TestFreshCachedLocalNEL(t *testing.T) {
	now := time.Now()
	s := &supervisor{
		registeredSerial: "serial-1",
		lastNELRaw:       "19.13.0",
		lastNELRawAt:     now,
	}

	got, _, ok := s.freshCachedLocalNEL("serial-1", 30*time.Second)
	if !ok {
		t.Fatal("expected fresh cached local NEL hit")
	}
	if got != "19.13.0" {
		t.Fatalf("unexpected local NEL: %q", got)
	}

	s.lastNELRawAt = now.Add(-31 * time.Second)
	if _, _, ok := s.freshCachedLocalNEL("serial-1", 30*time.Second); ok {
		t.Fatal("expected stale local NEL to miss freshness check")
	}
}
