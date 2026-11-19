package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestBuildACCExitTargetsMapsEmptyExportListByCode(t *testing.T) {
	acc := edgeAccConfigUpdate{
		Mode:      accModeFull,
		Direction: accDirectionOutbound,
		Groups: []edgeAccGroup{
			{Code: "HK"},
			{Code: "US", Default: true},
		},
	}
	vnet := edgeVNetIPUpdate{ExportEdge: []edgeVNetIPExport{
		{Code: "HK", Serial: "sn-hk"},
		{Code: "US", Serial: "sn-us"},
	}}

	targets, generation, err := buildACCExitTargets(acc, vnet)
	if err != nil {
		t.Fatalf("buildACCExitTargets error: %v", err)
	}
	if generation == 0 {
		t.Fatal("generation must be non-zero")
	}
	if len(targets) != 2 {
		t.Fatalf("targets=%d, want 2: %#v", len(targets), targets)
	}
	if targets[0].Code != "HK" || targets[0].SN != "sn-hk" || targets[0].ProxyName != "PROXY_HK" {
		t.Fatalf("unexpected HK target: %#v", targets[0])
	}
	if targets[1].Code != "US" || targets[1].SN != "sn-us" || !targets[1].IsDefault {
		t.Fatalf("unexpected US target: %#v", targets[1])
	}
	if targets[0].Generation != generation || targets[1].Generation != generation {
		t.Fatalf("target generations do not match %d: %#v", generation, targets)
	}
}

func TestBuildACCExitTargetsRejectsCodeAndExportListConflict(t *testing.T) {
	acc := edgeAccConfigUpdate{Groups: []edgeAccGroup{{
		Code:       "HK",
		ExportList: []string{"sn-us"},
	}}}
	vnet := edgeVNetIPUpdate{ExportEdge: []edgeVNetIPExport{
		{Code: "HK", Serial: "sn-hk"},
		{Code: "US", Serial: "sn-us"},
	}}

	if _, _, err := buildACCExitTargets(acc, vnet); err == nil {
		t.Fatal("expected conflicting code/exportList mapping to fail")
	}
}

func TestBuildACCExitTargetsRejectsMissingSN(t *testing.T) {
	acc := edgeAccConfigUpdate{Groups: []edgeAccGroup{{Code: "HK"}}}
	vnet := edgeVNetIPUpdate{ExportEdge: []edgeVNetIPExport{{Code: "HK"}}}
	if _, _, err := buildACCExitTargets(acc, vnet); err == nil {
		t.Fatal("expected empty export serial to fail")
	}
}

func TestResolveRouteLabelForExitKeepsExplicitCountryForSameDestination(t *testing.T) {
	tempDir := t.TempDir()
	s := &supervisor{cfg: config{
		runtimeDir:           tempDir,
		homeDir:              tempDir,
		snNELCacheTTL:        time.Minute,
		ipSNCacheTTL:         time.Minute,
		routeResolverTimeout: time.Second,
	}}
	r := newRouteResolver(s, nil)
	s.routeResolver = r

	acc := edgeAccConfigUpdate{
		Mode: accModeFull,
		Groups: []edgeAccGroup{
			{Code: "HK"},
			{Code: "US", Default: true},
		},
	}
	vnet := edgeVNetIPUpdate{ExportEdge: []edgeVNetIPExport{
		{Code: "HK", Serial: "sn-hk"},
		{Code: "US", Serial: "sn-us"},
	}}
	if _, err := r.applyEdgeVNetIPUpdate(vnet); err != nil {
		t.Fatalf("apply vnet: %v", err)
	}
	if _, err := r.applyEdgeAccUpdate(acc); err != nil {
		t.Fatalf("apply acc: %v", err)
	}
	_, generation, err := buildACCExitTargets(acc, vnet)
	if err != nil {
		t.Fatalf("build targets: %v", err)
	}
	r.snNELMu.Lock()
	r.snNELCache["sn-hk"] = snNELCacheEntry{NELs: []string{"19.13.0"}, ExpiresAt: time.Now().Add(time.Minute)}
	r.snNELCache["sn-us"] = snNELCacheEntry{NELs: []string{"19.17.0"}, ExpiresAt: time.Now().Add(time.Minute)}
	r.snNELMu.Unlock()

	hk, err := r.ResolveRouteLabelForExit(context.Background(), routeResolveV2Request{
		DstIP: "203.0.113.8", ExitCode: "HK", ExitSN: "sn-hk", Generation: generation,
	})
	if err != nil {
		t.Fatalf("resolve HK: %v", err)
	}
	us, err := r.ResolveRouteLabelForExit(context.Background(), routeResolveV2Request{
		DstIP: "203.0.113.8", ExitCode: "US", ExitSN: "sn-us", Generation: generation,
	})
	if err != nil {
		t.Fatalf("resolve US: %v", err)
	}
	if hk.DstSN != "sn-hk" || us.DstSN != "sn-us" || hk.Route40 == us.Route40 {
		t.Fatalf("explicit exits collapsed: hk=%+v us=%+v", hk, us)
	}

	_, err = r.ResolveRouteLabelForExit(context.Background(), routeResolveV2Request{
		DstIP: "203.0.113.8", ExitCode: "HK", ExitSN: "sn-hk", Generation: generation + 1,
	})
	if !errors.Is(err, errStaleExitGeneration) {
		t.Fatalf("stale generation error=%v, want %v", err, errStaleExitGeneration)
	}
}
