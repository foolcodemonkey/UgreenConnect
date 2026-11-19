package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConnectionWarmupRetryPolicy(t *testing.T) {
	delay, maxAttempts, ok := connectionWarmupRetryPolicy("no_export_sn_from_acc")
	if !ok {
		t.Fatalf("expected retry policy for no_export_sn_from_acc")
	}
	if delay != connectionWarmupNoExportRetryDelay {
		t.Fatalf("unexpected delay: got %s want %s", delay, connectionWarmupNoExportRetryDelay)
	}
	if maxAttempts != connectionWarmupNoExportRetryMax {
		t.Fatalf("unexpected max attempts: got %d want %d", maxAttempts, connectionWarmupNoExportRetryMax)
	}

	delay, maxAttempts, ok = connectionWarmupRetryPolicy("empty_nels_for_primary_acc_sn")
	if !ok {
		t.Fatalf("expected retry policy for empty_nels_for_primary_acc_sn")
	}
	if delay != connectionWarmupEmptyNELRetryDelay {
		t.Fatalf("unexpected delay: got %s want %s", delay, connectionWarmupEmptyNELRetryDelay)
	}
	if maxAttempts != connectionWarmupEmptyNELRetryMax {
		t.Fatalf("unexpected max attempts: got %d want %d", maxAttempts, connectionWarmupEmptyNELRetryMax)
	}

	if _, _, ok := connectionWarmupRetryPolicy("other_reason"); ok {
		t.Fatalf("unexpected retry policy for unsupported reason")
	}
}

func TestConnectionWarmupPendingReason(t *testing.T) {
	if got := connectionWarmupPendingReason(&routePendingError{Reason: "no_export_sn_from_acc"}); got != "no_export_sn_from_acc" {
		t.Fatalf("unexpected pending reason: %q", got)
	}
	if got := connectionWarmupPendingReason(errors.New(" timeout ")); got != "timeout" {
		t.Fatalf("unexpected trimmed error reason: %q", got)
	}
}

func TestScheduleConnectionInputsWarmupRunningKeepsDelayUntilTimerFires(t *testing.T) {
	s := &supervisor{
		authGateway:             &authGateway{session: authSession{AccessToken: "token"}},
		connectionWarmupRunning: true,
		warmupPendingAttempts:   make(map[string]int),
	}

	s.scheduleConnectionInputsWarmup("rerun:no_export_sn_from_acc", 20*time.Millisecond)

	s.mu.Lock()
	if s.connectionWarmupPending {
		s.mu.Unlock()
		t.Fatalf("expected delayed rerun to wait for timer before becoming pending")
	}
	if s.scheduledWarmupTimer == nil {
		s.mu.Unlock()
		t.Fatalf("expected delayed timer while warmup is running")
	}
	s.mu.Unlock()

	time.Sleep(60 * time.Millisecond)

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.connectionWarmupPending {
		t.Fatalf("expected timer-fired rerun to become pending while warmup is still running")
	}
	if s.lastConnectionWarmupHint != "rerun:no_export_sn_from_acc" {
		t.Fatalf("unexpected warmup hint after timer fire: %q", s.lastConnectionWarmupHint)
	}
	if s.scheduledWarmupTimer != nil {
		t.Fatalf("expected timer to be cleared after it fires")
	}
}

func TestScheduleConnectionInputsWarmupKeepsEarlierTimer(t *testing.T) {
	s := &supervisor{
		authGateway:           &authGateway{session: authSession{AccessToken: "token"}},
		warmupPendingAttempts: make(map[string]int),
	}

	s.scheduleConnectionInputsWarmup("first", 200*time.Millisecond)

	s.mu.Lock()
	firstAt := s.scheduledWarmupAt
	s.mu.Unlock()

	s.scheduleConnectionInputsWarmup("second", 400*time.Millisecond)
	defer s.clearScheduledConnectionInputsWarmup()

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scheduledWarmupTimer == nil {
		t.Fatalf("expected delayed warmup timer")
	}
	if s.scheduledWarmupReason != "second" {
		t.Fatalf("expected latest reason to be retained, got %q", s.scheduledWarmupReason)
	}
	if !s.scheduledWarmupAt.Equal(firstAt) {
		t.Fatalf("expected earlier scheduled time to be kept")
	}
}

func TestClearScheduledConnectionInputsWarmupResetsPendingState(t *testing.T) {
	s := &supervisor{
		warmupPendingAttempts: map[string]int{
			"no_export_sn_from_acc": 1,
		},
		connectionWarmupPending:   true,
		lastWarmupPendingReason:   "no_export_sn_from_acc",
		lastWarmupPendingAt:       time.Now(),
		lastWarmupPendingAttempts: 1,
	}
	s.scheduledWarmupTimer = time.AfterFunc(time.Minute, func() {})

	s.clearScheduledConnectionInputsWarmup()

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.connectionWarmupPending {
		t.Fatalf("expected pending rerun flag to be cleared")
	}
	if s.scheduledWarmupTimer != nil {
		t.Fatalf("expected timer to be cleared")
	}
	if s.lastWarmupPendingReason != "" {
		t.Fatalf("expected pending reason to be cleared")
	}
	if !s.lastWarmupPendingAt.IsZero() {
		t.Fatalf("expected pending timestamp to be cleared")
	}
	if s.lastWarmupPendingAttempts != 0 {
		t.Fatalf("expected pending attempts to be reset")
	}
	if len(s.warmupPendingAttempts) != 0 {
		t.Fatalf("expected attempt map to be reset")
	}
}

func TestHandleAuthSessionChangedSchedulesSessionWarmup(t *testing.T) {
	s := &supervisor{
		authGateway:           &authGateway{session: authSession{AccessToken: "token"}},
		warmupPendingAttempts: make(map[string]int),
	}

	s.handleAuthSessionChanged(true)
	defer s.clearScheduledConnectionInputsWarmup()

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scheduledWarmupTimer == nil {
		t.Fatalf("expected session-ready warmup timer")
	}
	if s.scheduledWarmupReason != "session-ready" {
		t.Fatalf("unexpected scheduled warmup reason: %q", s.scheduledWarmupReason)
	}
	if s.scheduledWarmupAt.IsZero() {
		t.Fatalf("expected scheduled warmup time")
	}
}

func TestRecoverWarmupControlPlaneMetadataAppliesAccelerationACCOnly(t *testing.T) {
	dir := t.TempDir()
	gw := &testMqttGateway{
		queryNELs: map[string][]string{
			"sn-hk": []string{"19.13.0"},
		},
	}
	s := &supervisor{
		cfg: config{
			runtimeDir:           dir,
			routeResolverTimeout: time.Second,
		},
		runtimeCache:     newRuntimeCacheStore(filepath.Join(dir, "runtime-cache.json")),
		mqttGateway:      gw,
		authGateway:      &authGateway{session: authSession{AccessToken: "token"}},
		registeredSerial: "serial-1",
		localSN:          "local-sn",
		cloudSN:          "cloud-sn",
		lastNELRaw:       "22.53.0",
	}
	s.routeResolver = newRouteResolver(s, gw)

	payload := map[string]any{
		"localNel": "22.53.0",
		"vnetIp": map[string]any{
			"vnetip": "100.63.1.46",
			"exportEdge": []any{
				map[string]any{
					"serial": "sn-hk",
					"code":   "HK",
					"index":  1,
					"vnetIp": "100.64.0.5",
				},
			},
		},
		"groups": []any{
			map[string]any{
				"name":       "hk",
				"code":       "HK",
				"default":    true,
				"exportList": []any{"sn-hk"},
			},
		},
	}

	s.recoverWarmupControlPlaneMetadata("rerun:no_export_sn_from_vnet", payload)

	catalog, defaultSN := s.routeResolver.buildACCDeviceCatalog()
	if len(catalog) != 0 || defaultSN != "" {
		t.Fatalf("expected ACC-only warmup recovery not to populate VNET catalog, got catalog=%d defaultSN=%q", len(catalog), defaultSN)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	target, state, err := s.routeResolver.TryResolvePrimaryACCRemoteRoute(ctx)
	if err == nil || state != routeReadyPending || target != nil {
		t.Fatalf("expected ACC-only warmup not to recover primary route, state=%s err=%v target=%+v", state, err, target)
	}

	snapshot := s.runtimeCache.Snapshot()
	if snapshot.AccConfig == nil {
		t.Fatalf("expected runtime cache to persist recovered control-plane metadata, got %+v", snapshot)
	}
	if snapshot.VNetIP != nil {
		t.Fatalf("expected warmup recovery to ignore vnetip metadata, got %+v", snapshot.VNetIP)
	}
}

func TestEnsureRuntimeCacheForStartupSessionCreatesFile(t *testing.T) {
	dir := t.TempDir()
	s := &supervisor{
		authGateway:  &authGateway{session: authSession{AccessToken: "token"}},
		runtimeCache: newRuntimeCacheStore(filepath.Join(dir, "runtime-cache.json")),
	}

	s.ensureRuntimeCacheForStartupSession(filepath.Join(dir, "auth-session.json"))

	if _, err := os.Stat(s.runtimeCache.Path()); err != nil {
		t.Fatalf("expected runtime cache file to be created: %v", err)
	}
}

func TestHydrateRuntimeCacheAfterLoginSanitizesRouteRestoreFields(t *testing.T) {
	dir := t.TempDir()
	store := newRuntimeCacheStore(filepath.Join(dir, "runtime-cache.json"))
	s := &supervisor{
		cfg:          config{runtimeDir: dir},
		runtimeCache: store,
	}
	if err := store.Update(func(data *runtimeCacheFile) {
		data.RegisteredSerial = "serial-1"
		data.AccConfig = &edgeAccConfigUpdate{Groups: []edgeAccGroup{{Code: "HK", ExportList: []string{"sn-1"}, Default: true}}}
		data.VNetIP = &edgeVNetIPUpdate{ExportEdge: []edgeVNetIPExport{{Serial: "sn-1", Code: "HK"}}}
		data.SelectedAcc = &selectedACCDeviceState{SelectedSN: "sn-1", UpdatedAt: time.Now()}
		data.Routes = map[string]persistedACCRouteState{
			"sn-1": {RegisteredSerial: "serial-1", SN: "sn-1", NEL: "19.13.0", Route40: 19923152, RouteLabel: 19923152, UpdatedAt: time.Now()},
		}
		data.Links = &runtimeCachedLinks{RegisteredSerial: "serial-1", Payload: map[string]any{"Links": []any{map[string]any{"name": "nc"}}}, Source: "unit-test", UpdatedAt: time.Now()}
		data.LocalNEL = &runtimeCachedLocalNEL{RegisteredSerial: "serial-1", Value: "19.13.0", Source: "unit-test", UpdatedAt: time.Now()}
	}); err != nil {
		t.Fatalf("seed runtime cache: %v", err)
	}
	for _, path := range legacyRouteResolverSessionFilePaths(dir) {
		if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
			t.Fatalf("seed legacy route restore file %s: %v", path, err)
		}
	}

	s.hydrateRuntimeCacheAfterLogin()

	snapshot := store.Snapshot()
	if snapshot.AccConfig != nil || snapshot.VNetIP != nil || snapshot.SelectedAcc != nil || len(snapshot.Routes) != 0 {
		t.Fatalf("expected route-bound restore fields to be scrubbed, got %+v", snapshot)
	}
	if snapshot.Links == nil || snapshot.LocalNEL == nil {
		t.Fatalf("expected warmup-oriented cache to be preserved, got %+v", snapshot)
	}
	for _, path := range legacyRouteResolverSessionFilePaths(dir) {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("expected legacy route restore file to be removed during login hydrate: path=%s err=%v", path, err)
		}
	}
}

func TestEnsureRuntimeCacheForStartupSessionSanitizesExistingRuntimeCache(t *testing.T) {
	dir := t.TempDir()
	store := newRuntimeCacheStore(filepath.Join(dir, "runtime-cache.json"))
	s := &supervisor{
		cfg:          config{runtimeDir: dir},
		authGateway:  &authGateway{session: authSession{AccessToken: "token"}},
		runtimeCache: store,
	}
	if err := store.Update(func(data *runtimeCacheFile) {
		data.RegisteredSerial = "serial-1"
		data.AccConfig = &edgeAccConfigUpdate{Groups: []edgeAccGroup{{Code: "HK", ExportList: []string{"sn-1"}, Default: true}}}
		data.VNetIP = &edgeVNetIPUpdate{ExportEdge: []edgeVNetIPExport{{Serial: "sn-1", Code: "HK"}}}
		data.SelectedAcc = &selectedACCDeviceState{SelectedSN: "sn-1", UpdatedAt: time.Now()}
		data.Routes = map[string]persistedACCRouteState{
			"sn-1": {RegisteredSerial: "serial-1", SN: "sn-1", NEL: "19.13.0", Route40: 19923152, RouteLabel: 19923152, UpdatedAt: time.Now()},
		}
		data.Links = &runtimeCachedLinks{RegisteredSerial: "serial-1", Payload: map[string]any{"Links": []any{map[string]any{"name": "nc"}}}, Source: "unit-test", UpdatedAt: time.Now()}
	}); err != nil {
		t.Fatalf("seed runtime cache: %v", err)
	}
	for _, path := range legacyRouteResolverSessionFilePaths(dir) {
		if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
			t.Fatalf("seed legacy route restore file %s: %v", path, err)
		}
	}

	s.ensureRuntimeCacheForStartupSession(filepath.Join(dir, "auth-session.json"))

	snapshot := store.Snapshot()
	if snapshot.AccConfig != nil || snapshot.VNetIP != nil || snapshot.SelectedAcc != nil || len(snapshot.Routes) != 0 {
		t.Fatalf("expected startup session restore to scrub route-bound fields, got %+v", snapshot)
	}
	if snapshot.Links == nil {
		t.Fatalf("expected startup session restore to preserve warmup cache, got %+v", snapshot)
	}
	for _, path := range legacyRouteResolverSessionFilePaths(dir) {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("expected legacy route restore file to be removed during startup restore: path=%s err=%v", path, err)
		}
	}
}

func TestFreshWarmupLinksPayloadAllowsPendingReasonWhenRouteSnapshotReady(t *testing.T) {
	now := time.Now()
	s := &supervisor{
		cfg:                     config{snNELCacheTTL: 5 * time.Minute},
		registeredSerial:        "serial-1",
		lastLinksPayload:        map[string]any{"Links": []any{map[string]any{"name": "nc"}}},
		lastLinksPayloadAt:      now,
		lastAccPayloadAt:        now,
		lastConnectionWarmupAt:  now,
		lastWarmupPendingReason: "no_export_sn_from_acc",
	}
	r := &routeResolver{
		s:              s,
		accConfig:      edgeAccConfigUpdate{Groups: []edgeAccGroup{{Code: "HK", ExportList: []string{"sn-1"}, Default: true}}},
		vnetConfig:     edgeVNetIPUpdate{ExportEdge: []edgeVNetIPExport{{Serial: "sn-1", Code: "HK"}}},
		lastGoodRoutes: map[string]persistedACCRouteState{"sn-1": {RegisteredSerial: "serial-1", SN: "sn-1", NEL: "19.13.0", Route40: 19923152, RouteLabel: 19923152, RouteSource: "acc-route-cache", UpdatedAt: now}},
		snNELCache:     make(map[string]snNELCacheEntry),
		accRouteStates: make(map[string]accRouteState),
	}
	s.routeResolver = r

	payload, reason, ok := s.freshWarmupLinksPayload("serial-1")
	if !ok {
		t.Fatalf("expected cache hit with soft pending reason, got reason=%q", reason)
	}
	if payload == nil {
		t.Fatalf("expected payload on cache hit")
	}
	if reason == "" || !strings.Contains(reason, "pending=no_export_sn_from_acc") {
		t.Fatalf("expected pending reason to be kept in hint, got %q", reason)
	}
}
