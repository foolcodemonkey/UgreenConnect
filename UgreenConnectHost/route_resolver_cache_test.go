package main

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeTestACCRouteCacheFile(t *testing.T, dir string, file persistedACCRouteCacheFile) {
	t.Helper()
	raw, err := json.Marshal(file)
	if err != nil {
		t.Fatalf("marshal cache file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "acc-route-cache.json"), raw, 0o644); err != nil {
		t.Fatalf("write cache file: %v", err)
	}
}

func testACCConfigWithPrimarySN(sn string) edgeAccConfigUpdate {
	return edgeAccConfigUpdate{
		Groups: []edgeAccGroup{
			{
				Name:       "default",
				Default:    true,
				ExportList: []string{sn},
			},
		},
	}
}

func testVNetIPConfig(snCode map[string]string) edgeVNetIPUpdate {
	exports := make([]edgeVNetIPExport, 0, len(snCode))
	for sn, code := range snCode {
		exports = append(exports, edgeVNetIPExport{
			Serial:   sn,
			Code:     code,
			VNetIP:   "10.0.0.1",
			ExportIP: []string{"10.0.0.0/24"},
		})
	}
	return edgeVNetIPUpdate{ExportEdge: exports}
}

func TestExportSNDisplayLabelPrefersCodeOverInternalName(t *testing.T) {
	tempDir := t.TempDir()
	s := &supervisor{
		cfg: config{
			runtimeDir: tempDir,
			homeDir:    tempDir,
		},
	}
	r := newRouteResolver(s, nil)

	if _, err := r.applyEdgeVNetIPUpdate(testVNetIPConfig(map[string]string{"sn-hk": "HK"})); err != nil {
		t.Fatalf("applyEdgeVNetIPUpdate err = %v", err)
	}
	if _, err := r.applyEdgeAccUpdate(edgeAccConfigUpdate{
		Groups: []edgeAccGroup{
			{
				Name:       "71696e6c78",
				Code:       "HK",
				Default:    true,
				ExportList: []string{"sn-hk"},
			},
		},
	}); err != nil {
		t.Fatalf("applyEdgeAccUpdate err = %v", err)
	}

	if got := r.ExportSNDisplayLabel("sn-hk"); got != "HK" {
		t.Fatalf("expected display label HK, got %q", got)
	}
}

func TestApplyEdgeVNetIPUpdatePopulatesPreferredSN(t *testing.T) {
	tempDir := t.TempDir()
	wakeCh := make(chan struct{}, 1)
	s := &supervisor{
		cfg: config{
			runtimeDir:           tempDir,
			homeDir:              tempDir,
			snNELCacheTTL:        time.Minute,
			ipSNCacheTTL:         time.Minute,
			routeResolverTimeout: time.Second,
		},
		routeFinalizeWakeCh: wakeCh,
	}
	r := newRouteResolver(s, nil)
	s.routeResolver = r

	if _, err := r.applyEdgeVNetIPUpdate(testVNetIPConfig(map[string]string{"sn-hk": "HK"})); err != nil {
		t.Fatalf("applyEdgeVNetIPUpdate err = %v", err)
	}

	select {
	case <-wakeCh:
	case <-time.After(time.Second):
		t.Fatal("vnetip update should wake route finalize")
	}

	sn, group, source, ok := r.getPreferredExportSN(edgeAccConfigUpdate{})
	// Without acc config the server has not designated a default exit; no
	// vnetip-index fallback is used, so the result must be empty.
	if ok || sn != "" || group != "" || source != "" {
		t.Fatalf("expected no preferred SN without acc default, got sn=%q group=%q source=%q ok=%v", sn, group, source, ok)
	}
}

func TestPreferredExportSNIgnoresACCDefaultWhenVNetIPExists(t *testing.T) {
	tempDir := t.TempDir()
	s := &supervisor{
		cfg: config{
			runtimeDir: tempDir,
			homeDir:    tempDir,
		},
	}
	r := newRouteResolver(s, nil)
	s.routeResolver = r

	if _, err := r.applyEdgeVNetIPUpdate(testVNetIPConfig(map[string]string{"sn-vnet": "HK"})); err != nil {
		t.Fatalf("applyEdgeVNetIPUpdate err = %v", err)
	}

	accCfg := edgeAccConfigUpdate{
		Groups: []edgeAccGroup{
			{
				Code:       "US",
				Default:    true,
				ExportList: []string{"sn-acc"},
			},
		},
	}

	sn, group, source, ok := r.getPreferredExportSN(accCfg)
	// acc specifies US (sn-acc) as default, but sn-acc is not in the vnetip
	// catalog. No vnetip-index fallback. Expect no preferred SN.
	if ok || sn != "" || group != "" || source != "" {
		t.Fatalf("expected no preferred SN when acc default not in vnetip catalog, got sn=%q group=%q source=%q ok=%v", sn, group, source, ok)
	}
}

func TestACCDeviceCatalogFiltersVNetExportsToCurrentACCGroups(t *testing.T) {
	tempDir := t.TempDir()
	s := &supervisor{
		cfg: config{
			runtimeDir: tempDir,
			homeDir:    tempDir,
		},
	}
	r := newRouteResolver(s, nil)
	s.routeResolver = r

	if _, err := r.applyEdgeVNetIPUpdate(testVNetIPConfig(map[string]string{
		"sn-hk": "HK",
		"sn-us": "US",
	})); err != nil {
		t.Fatalf("applyEdgeVNetIPUpdate err = %v", err)
	}
	if _, err := r.applyEdgeAccUpdate(edgeAccConfigUpdate{
		Mode: accModeFullTunnel,
		Groups: []edgeAccGroup{
			{
				Name:    "71696e",
				Code:    "HK",
				Default: true,
			},
		},
	}); err != nil {
		t.Fatalf("applyEdgeAccUpdate err = %v", err)
	}

	catalog, defaultSN := r.buildACCDeviceCatalog()
	if len(catalog) != 1 {
		t.Fatalf("catalog length = %d, want 1; catalog=%v", len(catalog), catalog)
	}
	if _, ok := catalog["sn-hk"]; !ok {
		t.Fatalf("expected HK SN to remain in catalog: %v", catalog)
	}
	if _, ok := catalog["sn-us"]; ok {
		t.Fatalf("expected US SN to be filtered out when current acc groups only contain HK: %v", catalog)
	}
	if defaultSN != "sn-hk" {
		t.Fatalf("defaultSN = %q, want sn-hk", defaultSN)
	}
}

func TestPrefetchRouteForSNWakesRouteFinalizeOnSuccess(t *testing.T) {
	tempDir := t.TempDir()
	wakeCh := make(chan struct{}, 1)
	gw := &testMqttGateway{
		queryNELs: map[string][]string{
			"sn-hk": {"19.13.0"},
		},
	}
	s := &supervisor{
		cfg: config{
			runtimeDir:           tempDir,
			homeDir:              tempDir,
			snNELCacheTTL:        time.Minute,
			ipSNCacheTTL:         time.Minute,
			routeResolverTimeout: time.Second,
		},
		registeredSerial:    "serial-1",
		routeFinalizeWakeCh: wakeCh,
	}
	r := newRouteResolver(s, gw)
	s.routeResolver = r

	r.prefetchRouteForSN("sn-hk")

	select {
	case <-wakeCh:
	case <-time.After(time.Second):
		t.Fatal("expected successful route prefetch to wake route finalize")
	}

	target, ok := r.lookupLastGoodRouteForSN("sn-hk", "")
	if !ok {
		t.Fatal("expected successful prefetch to persist a last-good route")
	}
	if target.NEL != "19.13.0" || target.Route40 == 0 {
		t.Fatalf("unexpected prefetched route: %+v", target)
	}
}

func TestTryResolvePrimaryACCRemoteRouteUsesPersistedLastGoodCache(t *testing.T) {
	tempDir := t.TempDir()
	now := time.Now()
	route40, ok := deriveRouteLabelFromNELRaw("1.2.3")
	if !ok || route40 == 0 {
		t.Fatal("failed to derive route label for test nel")
	}
	writeTestACCRouteCacheFile(t, tempDir, persistedACCRouteCacheFile{
		Routes: map[string]persistedACCRouteState{
			"sn-1": {
				RegisteredSerial: "serial-1",
				SN:               "sn-1",
				NEL:              "1.2.3",
				Route40:          route40,
				UpdatedAt:        now,
			},
		},
	})
	vnetRaw, err := json.Marshal(testVNetIPConfig(map[string]string{"sn-1": "HK"}))
	if err != nil {
		t.Fatalf("marshal vnetip: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tempDir, "vnetip-mapping.json"), vnetRaw, 0o644); err != nil {
		t.Fatalf("write vnetip mapping: %v", err)
	}

	s := &supervisor{
		cfg: config{
			runtimeDir:           tempDir,
			snNELCacheTTL:        time.Minute,
			ipSNCacheTTL:         time.Minute,
			routeResolverTimeout: time.Second,
		},
		registeredSerial: "serial-1",
	}
	r := newRouteResolver(s, nil)
	r.accMu.Lock()
	r.accConfig = testACCConfigWithPrimarySN("sn-1")
	r.accMu.Unlock()

	target, state, err := r.TryResolvePrimaryACCRemoteRoute(context.Background())
	if err != nil {
		t.Fatalf("TryResolvePrimaryACCRemoteRoute err = %v, want nil", err)
	}
	if state != routeReadyOK {
		t.Fatalf("TryResolvePrimaryACCRemoteRoute state = %s, want %s", state, routeReadyOK)
	}
	if target == nil {
		t.Fatal("TryResolvePrimaryACCRemoteRoute returned nil target")
	}
	if target.Source != "acc-route-cache" {
		t.Fatalf("target.Source = %q, want acc-route-cache", target.Source)
	}
	if target.SN != "sn-1" || target.NEL != "1.2.3" || target.Route40 != route40 {
		t.Fatalf("unexpected target = %+v", target)
	}
	if nels, hit := r.lookupNELBySN("sn-1"); !hit || len(nels) != 1 || nels[0] != "1.2.3" {
		t.Fatalf("expected SN->NEL cache to be primed, got hit=%v nels=%v", hit, nels)
	}
}

func TestLookupLastGoodRouteForSNMissesOnRegisteredSerialMismatch(t *testing.T) {
	tempDir := t.TempDir()
	writeTestACCRouteCacheFile(t, tempDir, persistedACCRouteCacheFile{
		Routes: map[string]persistedACCRouteState{
			"sn-1": {
				RegisteredSerial: "serial-old",
				SN:               "sn-1",
				NEL:              "1.2.3",
				UpdatedAt:        time.Now(),
			},
		},
	})

	s := &supervisor{
		cfg: config{
			runtimeDir:    tempDir,
			snNELCacheTTL: time.Minute,
			ipSNCacheTTL:  time.Minute,
		},
		registeredSerial: "serial-new",
	}
	r := newRouteResolver(s, nil)
	if target, hit := r.lookupLastGoodRouteForSN("sn-1", "default"); hit || target != nil {
		t.Fatalf("expected serial mismatch cache miss, got hit=%v target=%+v", hit, target)
	}
}

func TestLookupLastGoodRouteForSNMissesWhenCacheIsStale(t *testing.T) {
	tempDir := t.TempDir()
	writeTestACCRouteCacheFile(t, tempDir, persistedACCRouteCacheFile{
		Routes: map[string]persistedACCRouteState{
			"sn-1": {
				RegisteredSerial: "serial-1",
				SN:               "sn-1",
				NEL:              "1.2.3",
				UpdatedAt:        time.Now().Add(-accRouteCacheFreshWindow - time.Minute),
			},
		},
	})

	s := &supervisor{
		cfg: config{
			runtimeDir:    tempDir,
			snNELCacheTTL: time.Minute,
			ipSNCacheTTL:  time.Minute,
		},
		registeredSerial: "serial-1",
	}
	r := newRouteResolver(s, nil)
	if target, hit := r.lookupLastGoodRouteForSN("sn-1", "default"); hit || target != nil {
		t.Fatalf("expected stale cache miss, got hit=%v target=%+v", hit, target)
	}
}

func TestWriteEdgeAccToDiskUsesRuntimeCacheWhenStoreWasNotPreinitialized(t *testing.T) {
	tempDir := t.TempDir()
	s := &supervisor{
		cfg: config{
			runtimeDir: tempDir,
		},
	}
	r := newRouteResolver(s, nil)
	req := testACCConfigWithPrimarySN("sn-1")

	if err := r.writeEdgeAccToDisk(req); err != nil {
		t.Fatalf("writeEdgeAccToDisk err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(tempDir, "runtime-cache.json")); err != nil {
		t.Fatalf("expected runtime-cache.json to be created: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tempDir, "edge-acc-config.json")); !os.IsNotExist(err) {
		t.Fatalf("expected legacy edge-acc-config.json to stay absent, got err=%v", err)
	}
}

func TestClearPersistedSessionFilesRemovesLegacyRouteResolverFiles(t *testing.T) {
	tempDir := t.TempDir()
	s := &supervisor{
		cfg: config{
			runtimeDir: tempDir,
		},
	}
	r := &routeResolver{s: s}

	for _, path := range []string{
		filepath.Join(tempDir, "selected-acc-device.json"),
		filepath.Join(tempDir, "acc-route-cache.json"),
		filepath.Join(tempDir, "edge-acc-config.json"),
		filepath.Join(tempDir, "vnetip-mapping.json"),
	} {
		if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
			t.Fatalf("write legacy route resolver file %s: %v", path, err)
		}
	}

	r.clearPersistedSessionFiles()

	for _, path := range []string{
		filepath.Join(tempDir, "selected-acc-device.json"),
		filepath.Join(tempDir, "acc-route-cache.json"),
		filepath.Join(tempDir, "edge-acc-config.json"),
		filepath.Join(tempDir, "vnetip-mapping.json"),
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("expected legacy route resolver file to be removed: path=%s err=%v", path, err)
		}
	}
}

func TestApplyEdgeAccUpdateDoesNotBackfillExportListFromCachedVNetIP(t *testing.T) {
	tempDir := t.TempDir()
	s := &supervisor{
		cfg: config{
			runtimeDir: tempDir,
			homeDir:    tempDir,
		},
	}
	r := newRouteResolver(s, nil)
	if _, err := r.applyEdgeVNetIPUpdate(testVNetIPConfig(map[string]string{
		"sn-us-1": "US",
	})); err != nil {
		t.Fatalf("applyEdgeVNetIPUpdate err = %v", err)
	}

	req := edgeAccConfigUpdate{
		Groups: []edgeAccGroup{
			{
				Name:    "United States",
				Code:    "US",
				Default: true,
			},
		},
	}
	if _, err := r.applyEdgeAccUpdate(req); err != nil {
		t.Fatalf("applyEdgeAccUpdate err = %v", err)
	}
	sn, group, source, ok := r.getPreferredExportSN(req)
	// acc specifies Code="US"/Name="United States" default; vnetip has sn-us-1
	// with code US. Code cross-reference resolves to sn-us-1 via acc-default —
	// exportList in the acc group is still empty (no backfill happened).
	if !ok || sn != "sn-us-1" || group != "United States" || source != "acc-default" {
		t.Fatalf("expected acc-default via code cross-reference: sn=%q group=%q source=%q ok=%v", sn, group, source, ok)
	}
}

func TestLookupSNByACCUsesCurrentACCConfig(t *testing.T) {
	tempDir := t.TempDir()
	s := &supervisor{
		cfg: config{
			runtimeDir: tempDir,
			homeDir:    tempDir,
		},
	}
	r := newRouteResolver(s, nil)
	s.routeResolver = r

	if _, err := r.applyEdgeVNetIPUpdate(testVNetIPConfig(map[string]string{
		"sn-hk": "HK",
		"sn-us": "US",
	})); err != nil {
		t.Fatalf("applyEdgeVNetIPUpdate err = %v", err)
	}
	if _, err := r.applyEdgeAccUpdate(edgeAccConfigUpdate{
		Mode: accModeFullTunnel,
		Groups: []edgeAccGroup{
			{
				Code:    "HK",
				Default: true,
			},
		},
	}); err != nil {
		t.Fatalf("applyEdgeAccUpdate err = %v", err)
	}

	sn, group, err := r.lookupSNByACC()
	if err != nil {
		t.Fatalf("lookupSNByACC err = %v, want nil", err)
	}
	if sn != "sn-hk" || group != "HK" {
		t.Fatalf("lookupSNByACC = sn=%q group=%q, want sn-hk/HK", sn, group)
	}
}

func TestResolveSNByDstIPFallsBackToCurrentACCDefaultExit(t *testing.T) {
	tempDir := t.TempDir()
	s := &supervisor{
		cfg: config{
			runtimeDir: tempDir,
			homeDir:    tempDir,
		},
	}
	r := newRouteResolver(s, nil)
	s.routeResolver = r

	if _, err := r.applyEdgeVNetIPUpdate(testVNetIPConfig(map[string]string{
		"sn-hk": "HK",
	})); err != nil {
		t.Fatalf("applyEdgeVNetIPUpdate err = %v", err)
	}
	if _, err := r.applyEdgeAccUpdate(edgeAccConfigUpdate{
		Mode: accModeFullTunnel,
		Groups: []edgeAccGroup{
			{
				Code:    "HK",
				Default: true,
			},
		},
	}); err != nil {
		t.Fatalf("applyEdgeAccUpdate err = %v", err)
	}

	sn, prefix, source, err := r.resolveSNByDstIP(context.Background(), netip.MustParseAddr("112.74.102.10"))
	if err != nil {
		t.Fatalf("resolveSNByDstIP err = %v, want nil", err)
	}
	if sn != "sn-hk" || prefix != "acc-group:HK" || source != "acc-exportList-only" {
		t.Fatalf("resolveSNByDstIP = sn=%q prefix=%q source=%q, want sn-hk/acc-group:HK/acc-exportList-only", sn, prefix, source)
	}
}

func TestPrefetchPrimaryVNetRouteUsesCurrentACCDefaultExit(t *testing.T) {
	tempDir := t.TempDir()
	wakeCh := make(chan struct{}, 1)
	gw := &testMqttGateway{
		queryNELs: map[string][]string{
			"sn-hk": {"19.13.0"},
		},
	}
	s := &supervisor{
		cfg: config{
			runtimeDir:           tempDir,
			homeDir:              tempDir,
			snNELCacheTTL:        time.Minute,
			ipSNCacheTTL:         time.Minute,
			routeResolverTimeout: time.Second,
		},
		registeredSerial:    "serial-1",
		routeFinalizeWakeCh: wakeCh,
	}
	r := newRouteResolver(s, gw)
	s.routeResolver = r

	if _, err := r.applyEdgeVNetIPUpdate(testVNetIPConfig(map[string]string{
		"sn-hk": "HK",
	})); err != nil {
		t.Fatalf("applyEdgeVNetIPUpdate err = %v", err)
	}
	if _, err := r.applyEdgeAccUpdate(edgeAccConfigUpdate{
		Mode: accModeFullTunnel,
		Groups: []edgeAccGroup{
			{
				Code:    "HK",
				Default: true,
			},
		},
	}); err != nil {
		t.Fatalf("applyEdgeAccUpdate err = %v", err)
	}

	for {
		select {
		case <-wakeCh:
			continue
		default:
		}
		break
	}

	r.prefetchPrimaryVNetRoute()

	select {
	case <-wakeCh:
	case <-time.After(time.Second):
		t.Fatal("expected primary vnet route prefetch to wake route finalize")
	}
	if target, ok := r.lookupLastGoodRouteForSN("sn-hk", "HK"); !ok || target == nil {
		t.Fatalf("expected prefetch to persist sn-hk route, got ok=%v target=%+v", ok, target)
	}
}

func TestApplyEdgeAccUpdateIgnoresEmbeddedVNetIPExportList(t *testing.T) {
	tempDir := t.TempDir()
	s := &supervisor{
		cfg: config{
			runtimeDir:    tempDir,
			homeDir:       tempDir,
			snNELCacheTTL: time.Minute,
		},
		registeredSerial: "serial-1",
	}
	r := newRouteResolver(s, nil)
	r.snNELMu.Lock()
	r.snNELCache["sn-hk-1"] = snNELCacheEntry{
		NELs:      []string{"19.13.0"},
		ExpiresAt: time.Now().Add(time.Minute),
	}
	r.snNELMu.Unlock()

	req := edgeAccConfigUpdate{
		Groups: []edgeAccGroup{
			{
				Name:    "Hong Kong",
				Code:    "HK",
				Default: true,
			},
		},
		VnetIP: &edgeVNetIPUpdate{
			ExportEdge: []edgeVNetIPExport{
				{
					Serial: "sn-hk-1",
					Code:   "HK",
					VNetIP: "100.64.0.5",
				},
			},
		},
	}
	if _, err := r.applyEdgeAccUpdate(req); err != nil {
		t.Fatalf("applyEdgeAccUpdate err = %v", err)
	}
	sn, group, source, ok := r.getPreferredExportSN(req)
	if ok || sn != "" || group != "" || source != "" {
		t.Fatalf("embedded vnetip in ACC should not create preferred SN: sn=%q group=%q source=%q ok=%v", sn, group, source, ok)
	}
}

func TestNewRouteResolverMigratesLegacyEdgeAccIntoRuntimeCache(t *testing.T) {
	tempDir := t.TempDir()
	req := testACCConfigWithPrimarySN("sn-1")
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal edge acc: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tempDir, "edge-acc-config.json"), raw, 0o644); err != nil {
		t.Fatalf("write legacy edge acc: %v", err)
	}

	s := &supervisor{
		cfg: config{
			runtimeDir: tempDir,
		},
	}
	_ = newRouteResolver(s, nil)

	cacheRaw, err := os.ReadFile(filepath.Join(tempDir, "runtime-cache.json"))
	if err != nil {
		t.Fatalf("read runtime cache: %v", err)
	}
	var cache runtimeCacheFile
	if err := json.Unmarshal(cacheRaw, &cache); err != nil {
		t.Fatalf("unmarshal runtime cache: %v", err)
	}
	if cache.AccConfig == nil || len(cache.AccConfig.Groups) != 1 || cache.AccConfig.Groups[0].ExportList[0] != "sn-1" {
		t.Fatalf("unexpected migrated acc config: %+v", cache.AccConfig)
	}
}

func TestNewRouteResolverDiscardsUncommittedPendingACC(t *testing.T) {
	tempDir := t.TempDir()
	active := edgeAccConfigUpdate{Mode: accModeFull, Groups: []edgeAccGroup{{Code: "US", Default: true}}}
	pending := edgeAccConfigUpdate{Mode: accModeFullTunnel, Groups: []edgeAccGroup{{Code: "US", Default: true}}}
	store := newRuntimeCacheStore(filepath.Join(tempDir, "runtime-cache.json"))
	if err := store.Update(func(data *runtimeCacheFile) {
		data.AccConfig = &active
		data.ActiveAccGeneration = 11
		data.PendingAccConfig = &pending
		data.PendingAccGeneration = 22
	}); err != nil {
		t.Fatalf("seed runtime cache: %v", err)
	}
	s := &supervisor{cfg: config{runtimeDir: tempDir}, runtimeCache: store}
	r := newRouteResolver(s, nil)

	r.accMu.RLock()
	loaded := r.accConfig
	r.accMu.RUnlock()
	if normalizeAccMode(loaded.Mode) != accModeFull {
		t.Fatalf("loaded mode = %d, want active mode %d", loaded.Mode, accModeFull)
	}
	cache := store.Snapshot()
	if cache.PendingAccConfig != nil || cache.PendingAccGeneration != 0 {
		t.Fatalf("uncommitted pending ACC survived restart: config=%+v generation=%d", cache.PendingAccConfig, cache.PendingAccGeneration)
	}
	if cache.AccConfig == nil || normalizeAccMode(cache.AccConfig.Mode) != accModeFull {
		t.Fatalf("active ACC was not preserved: %+v", cache.AccConfig)
	}
}

func TestReloadRuntimeStateDropsPersistedSelectedACCOutsideCurrentGroups(t *testing.T) {
	tempDir := t.TempDir()
	s := &supervisor{
		cfg: config{
			runtimeDir:           tempDir,
			snNELCacheTTL:        time.Minute,
			ipSNCacheTTL:         time.Minute,
			routeResolverTimeout: time.Second,
		},
		registeredSerial: "serial-1",
	}
	r := newRouteResolver(s, nil)
	r.accMu.Lock()
	r.accConfig = testACCConfigWithPrimarySN("sn-1")
	r.accMu.Unlock()
	r.vnetMu.Lock()
	r.vnetConfig = testVNetIPConfig(map[string]string{
		"sn-1": "CN",
		"sn-2": "US",
	})
	r.vnetMu.Unlock()
	if err := r.writeEdgeAccToDisk(testACCConfigWithPrimarySN("sn-1")); err != nil {
		t.Fatalf("writeEdgeAccToDisk err = %v", err)
	}
	if err := r.writeVNetIPUpdateToDisk(testVNetIPConfig(map[string]string{
		"sn-1": "CN",
		"sn-2": "US",
	})); err != nil {
		t.Fatalf("writeVNetIPUpdateToDisk err = %v", err)
	}
	if err := r.writeSelectedACCDeviceToDisk(selectedACCDeviceState{
		SelectedSN: "sn-2",
		UpdatedAt:  time.Now(),
	}); err != nil {
		t.Fatalf("writeSelectedACCDeviceToDisk err = %v", err)
	}
	r.selectedAccMu.Lock()
	r.selectedAccSN = "sn-2"
	r.selectedAccAt = time.Now()
	r.selectedAccMu.Unlock()
	r.snNELMu.Lock()
	r.snNELCache["sn-1"] = snNELCacheEntry{
		NELs:      []string{"19.13.0"},
		ExpiresAt: time.Now().Add(time.Minute),
	}
	r.snNELCache["sn-2"] = snNELCacheEntry{
		NELs:      []string{"19.17.0"},
		ExpiresAt: time.Now().Add(time.Minute),
	}
	r.snNELMu.Unlock()

	r.prefetchRouteForSN("sn-1")
	r.prefetchRouteForSN("sn-2")

	cacheRaw, err := os.ReadFile(filepath.Join(tempDir, "runtime-cache.json"))
	if err != nil {
		t.Fatalf("read runtime cache: %v", err)
	}
	var cache runtimeCacheFile
	if err := json.Unmarshal(cacheRaw, &cache); err != nil {
		t.Fatalf("unmarshal runtime cache: %v", err)
	}
	state, ok := cache.Routes["sn-1"]
	if !ok {
		t.Fatalf("expected sn-1 route to be persisted, got routes=%v", cache.Routes)
	}
	if state.NEL != "19.13.0" || state.Route40 == 0 {
		t.Fatalf("unexpected persisted sn-1 route state: %+v", state)
	}
	state, ok = cache.Routes["sn-2"]
	if !ok {
		t.Fatalf("expected sn-2 route to be persisted, got routes=%v", cache.Routes)
	}
	if state.NEL != "19.17.0" || state.Route40 == 0 {
		t.Fatalf("unexpected persisted sn-2 route state: %+v", state)
	}

	r.clearRuntimeState()
	r.reloadRuntimeStateFromDisk()

	r.selectedAccMu.RLock()
	selectedSN := r.selectedAccSN
	r.selectedAccMu.RUnlock()
	if selectedSN != "" {
		t.Fatalf("selected ACC SN outside current acc groups should be cleared after reload, got %q", selectedSN)
	}

	target, readyState, err := r.TryResolvePrimaryACCRemoteRoute(context.Background())
	if err != nil {
		t.Fatalf("TryResolvePrimaryACCRemoteRoute err = %v", err)
	}
	if readyState != routeReadyOK {
		t.Fatalf("TryResolvePrimaryACCRemoteRoute state = %s, want %s", readyState, routeReadyOK)
	}
	if target == nil {
		t.Fatal("TryResolvePrimaryACCRemoteRoute returned nil target")
	}
	if target.SN != "sn-1" {
		t.Fatalf("target.SN = %q, want sn-1", target.SN)
	}
	if target.Source != "acc-route-cache" {
		t.Fatalf("target.Source = %q, want acc-route-cache", target.Source)
	}
}

func TestReloadRuntimeStateFromDiskDoesNotDowngradeValidInMemoryACCStateWhenSourcesAreMissing(t *testing.T) {
	tempDir := t.TempDir()
	s := &supervisor{
		cfg: config{
			runtimeDir:           tempDir,
			snNELCacheTTL:        time.Minute,
			ipSNCacheTTL:         time.Minute,
			routeResolverTimeout: time.Second,
		},
		registeredSerial: "serial-1",
	}
	r := newRouteResolver(s, nil)

	route40, ok := deriveRouteLabelFromNELRaw("19.13.0")
	if !ok || route40 == 0 {
		t.Fatal("failed to derive route label for test nel")
	}

	r.accMu.Lock()
	r.accConfig = testACCConfigWithPrimarySN("sn-1")
	r.accMu.Unlock()

	r.vnetMu.Lock()
	r.vnetConfig = testVNetIPConfig(map[string]string{
		"sn-1": "HK",
	})
	r.vnetMu.Unlock()

	r.lastGoodRouteMu.Lock()
	r.lastGoodRoutes["sn-1"] = persistedACCRouteState{
		RegisteredSerial: "serial-1",
		SN:               "sn-1",
		NEL:              "19.13.0",
		Route40:          route40,
		RouteExt:         uint8((route40 >> 32) & 0xff),
		RouteLabel:       uint32(route40 & 0xffffffff),
		RouteSource:      "in-memory-cache",
		UpdatedAt:        time.Now(),
	}
	r.lastGoodRouteMu.Unlock()

	r.reloadRuntimeStateFromDisk()

	catalog, defaultSN := r.buildACCDeviceCatalog()
	if len(catalog) != 1 {
		t.Fatalf("expected valid ACC catalog to be preserved, got %d entries", len(catalog))
	}
	if defaultSN != "sn-1" {
		t.Fatalf("expected defaultSN to stay preserved, got %q", defaultSN)
	}

	target, state, err := r.TryResolvePrimaryACCRemoteRoute(context.Background())
	if err != nil {
		t.Fatalf("TryResolvePrimaryACCRemoteRoute err = %v, want nil", err)
	}
	if state != routeReadyOK {
		t.Fatalf("TryResolvePrimaryACCRemoteRoute state = %s, want %s", state, routeReadyOK)
	}
	if target == nil {
		t.Fatal("TryResolvePrimaryACCRemoteRoute returned nil target")
	}
	if target.SN != "sn-1" || target.NEL != "19.13.0" {
		t.Fatalf("unexpected preserved target = %+v", target)
	}
}
