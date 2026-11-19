package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mqttgateway "github.com/oceanbluecloud/UgreenConnect/mihomo-host/internal/mqttgateway"
)

type testMqttGateway struct {
	healthResult    mqttgateway.HealthSnapshot
	healthErr       error
	setIdentityErr  error
	setIdentityCnt  int
	lastIdentity    mqttgateway.IdentityRequest
	resetErr        error
	resetCnt        int
	queryNELs       map[string][]string
	queryNELErr     error
	queryDevicesCnt int
}

func (g *testMqttGateway) Start(context.Context) error { return nil }
func (g *testMqttGateway) Stop(context.Context) error  { return nil }
func (g *testMqttGateway) ResetSessionState(context.Context) error {
	g.resetCnt++
	return g.resetErr
}
func (g *testMqttGateway) Health(context.Context) (mqttgateway.HealthSnapshot, error) {
	return g.healthResult, g.healthErr
}
func (g *testMqttGateway) Snapshot(context.Context) (mqttgateway.DeviceSnapshot, error) {
	return mqttgateway.DeviceSnapshot{}, nil
}
func (g *testMqttGateway) IsEmbedded() bool { return false }
func (g *testMqttGateway) QueryNEL(_ context.Context, sn string) ([]string, error) {
	if g.queryNELErr != nil {
		return nil, g.queryNELErr
	}
	if g.queryNELs != nil {
		if nels, ok := g.queryNELs[strings.TrimSpace(sn)]; ok {
			return append([]string(nil), nels...), nil
		}
	}
	return nil, nil
}
func (g *testMqttGateway) QueryDevices(context.Context, bool) (mqttgateway.QueryDevicesResult, error) {
	g.queryDevicesCnt++
	return mqttgateway.QueryDevicesResult{}, nil
}
func (g *testMqttGateway) RegisterNEL(context.Context, mqttgateway.RegisterNELRequest) error {
	return nil
}
func (g *testMqttGateway) SetIdentity(_ context.Context, req mqttgateway.IdentityRequest) error {
	g.setIdentityCnt++
	g.lastIdentity = req
	return g.setIdentityErr
}
func (g *testMqttGateway) SubscribeDevice(context.Context, mqttgateway.SubscribeDeviceRequest) error {
	return nil
}
func (g *testMqttGateway) SubmitReturnPath(context.Context, mqttgateway.ReturnPathRequest) error {
	return nil
}

func TestSyncMessagePumpWithSessionKeepsRunningWhenDisconnected(t *testing.T) {
	s := &supervisor{
		authGateway: &authGateway{session: authSession{AccessToken: "token"}},
		connState:   "DISCONNECTED",
	}
	defer s.stopMessagePump()

	s.syncMessagePumpWithSessionAndConn()

	s.mu.Lock()
	running := s.msgPumpRunning
	s.mu.Unlock()
	if !running {
		t.Fatalf("expected message pump to stay running with a valid session")
	}
}

func TestTriggerConnectionInputsWarmupWithGenerationSkipsStaleSession(t *testing.T) {
	s := &supervisor{
		authGateway:       &authGateway{session: authSession{AccessToken: "token"}},
		sessionGeneration: 2,
	}

	s.triggerConnectionInputsWarmupWithGeneration("session-ready", 1)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.connectionWarmupRunning {
		t.Fatalf("expected stale warmup trigger to be ignored")
	}
	if s.connectionWarmupPending {
		t.Fatalf("expected stale warmup trigger not to mark pending")
	}
}

func TestResetDataPlaneRuntimeStatePreservesControlPlaneHotState(t *testing.T) {
	now := time.Now()
	s := &supervisor{
		lastLinksPayload:            map[string]any{"links": []any{map[string]any{"name": "nc"}}},
		lastLinksPayloadAt:          now,
		lastAccPayload:              map[string]any{"groups": []any{map[string]any{"name": "acc"}}},
		lastAccPayloadAt:            now,
		lastNELRaw:                  "1.2.3",
		registeredSerial:            "serial-1",
		registeredDevice:            "edge",
		localSN:                     "local-sn",
		cloudSN:                     "cloud-sn",
		lastMQTTIdentityFingerprint: "fp-1",
		lastMQTTIdentitySyncedAt:    now,
		connectionWarmupRunning:     true,
		connectionWarmupPending:     true,
		routeFinalizeRunning:        true,
		routeFinalizePending:        true,
		dataPlaneApplyRunning:       true,
		dataPlaneApplyPending:       true,
		lastAppliedDataPlaneKey:     "apply-1",
		lastDataPlaneApplyAt:        now,
		lastDataPlaneApplySource:    "test",
		tunAllowed:                  true,
		connectInProgress:           true,
		localNELInProgress:          true,
		connectWaitCh:               make(chan struct{}, 1),
		scheduledWarmupTimer:        time.AfterFunc(time.Minute, func() {}),
		warmupPendingAttempts:       map[string]int{"pending": 1},
		lastConnectionWarmupAt:      now,
		lastConnectionWarmupHint:    "warm",
		lastWarmupPendingReason:     "pending",
		lastWarmupPendingAt:         now,
		lastWarmupPendingAttempts:   1,
	}
	defer s.clearScheduledConnectionInputsWarmup()

	s.resetDataPlaneRuntimeState()

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastLinksPayload == nil || s.lastAccPayload == nil {
		t.Fatalf("expected control-plane payloads to be preserved")
	}
	if s.lastNELRaw != "1.2.3" {
		t.Fatalf("expected lastNELRaw to be preserved, got %q", s.lastNELRaw)
	}
	if s.registeredSerial != "serial-1" || s.cloudSN != "cloud-sn" || s.localSN != "local-sn" {
		t.Fatalf("expected registered/session SN state to be preserved")
	}
	if s.lastMQTTIdentityFingerprint != "fp-1" {
		t.Fatalf("expected mqtt identity fingerprint to be preserved")
	}
	if s.connectionWarmupRunning != true || s.connectionWarmupPending != true {
		t.Fatalf("expected warmup state to be preserved")
	}
	if s.routeFinalizeRunning || s.routeFinalizePending {
		t.Fatalf("expected route finalize runtime state to be cleared")
	}
	if s.dataPlaneApplyRunning || s.dataPlaneApplyPending {
		t.Fatalf("expected data plane apply runtime state to be cleared")
	}
	if s.lastAppliedDataPlaneKey != "" {
		t.Fatalf("expected applied dataplane key to be cleared")
	}
	if s.tunAllowed {
		t.Fatalf("expected tunAllowed to be reset")
	}
	if s.connectInProgress || s.localNELInProgress {
		t.Fatalf("expected active connection flags to be cleared")
	}
}

func TestParkCoreForDisconnectSkipsIdleApplyWhenCoreStopped(t *testing.T) {
	s := &supervisor{
		tunAllowed:     true,
		desiredRunning: true,
	}

	if err := s.parkCoreForDisconnect(); err != nil {
		t.Fatalf("parkCoreForDisconnect returned error: %v", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tunAllowed {
		t.Fatalf("expected tunAllowed to be cleared")
	}
	if !s.desiredRunning {
		t.Fatalf("expected desiredRunning to stay unchanged when core is already stopped")
	}
}

func TestRunCoreDisconnectSequenceDrainsBeforeIdleApply(t *testing.T) {
	var calls []string
	err := runCoreDisconnectSequence(
		func() error { calls = append(calls, "drain"); return nil },
		func() error { calls = append(calls, "idle"); return nil },
		func() error { calls = append(calls, "stop"); return nil },
		func(error) { calls = append(calls, "fallback") },
	)
	if err != nil {
		t.Fatalf("runCoreDisconnectSequence: %v", err)
	}
	if got := strings.Join(calls, ","); got != "drain,idle" {
		t.Fatalf("disconnect calls=%s want drain,idle", got)
	}
}

func TestRunCoreDisconnectSequenceStopsCoreWhenDrainFails(t *testing.T) {
	var calls []string
	drainErr := errors.New("drain failed")
	err := runCoreDisconnectSequence(
		func() error { calls = append(calls, "drain"); return drainErr },
		func() error { calls = append(calls, "idle"); return nil },
		func() error { calls = append(calls, "stop"); return nil },
		func(cause error) {
			if !errors.Is(cause, drainErr) {
				t.Fatalf("fallback cause=%v want %v", cause, drainErr)
			}
			calls = append(calls, "fallback")
		},
	)
	if err != nil {
		t.Fatalf("runCoreDisconnectSequence: %v", err)
	}
	if got := strings.Join(calls, ","); got != "drain,fallback,stop" {
		t.Fatalf("disconnect calls=%s want drain,fallback,stop", got)
	}
}

func TestClearConnectionRuntimeCachesOnLogoutClearsControlPlaneHotState(t *testing.T) {
	now := time.Now()
	s := &supervisor{
		lastLinksPayload:            map[string]any{"links": []any{map[string]any{"name": "nc"}}},
		lastAccPayload:              map[string]any{"groups": []any{map[string]any{"name": "acc"}}},
		lastNELRaw:                  "1.2.3",
		registeredSerial:            "serial-1",
		registeredDevice:            "edge",
		localSN:                     "local-sn",
		cloudSN:                     "cloud-sn",
		lastMQTTIdentityFingerprint: "fp-1",
		lastMQTTIdentitySyncedAt:    now,
		warmupPendingAttempts:       map[string]int{"pending": 1},
		connectWaitCh:               make(chan struct{}, 1),
		routeResolver:               &routeResolver{},
		mqttGateway:                 &testMqttGateway{},
	}

	s.clearConnectionRuntimeCachesOnLogout()

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastLinksPayload != nil || s.lastAccPayload != nil {
		t.Fatalf("expected cached payloads to be cleared on logout")
	}
	if s.lastNELRaw != "" || s.registeredSerial != "" || s.cloudSN != "" || s.localSN != "" {
		t.Fatalf("expected session-bound hot state to be cleared on logout")
	}
	if s.lastMQTTIdentityFingerprint != "" || !s.lastMQTTIdentitySyncedAt.IsZero() {
		t.Fatalf("expected mqtt identity cache to be cleared on logout")
	}
	if len(s.warmupPendingAttempts) != 0 {
		t.Fatalf("expected warmup attempts to be reset on logout")
	}
	gw := s.mqttGateway.(*testMqttGateway)
	if gw.resetCnt != 1 {
		t.Fatalf("expected mqtt gateway reset to be called once, got %d", gw.resetCnt)
	}
}

func TestClearConnectionRuntimeCachesOnLogoutIgnoresMQTTGatewayResetError(t *testing.T) {
	s := &supervisor{
		mqttGateway: &testMqttGateway{resetErr: context.DeadlineExceeded},
	}

	s.clearConnectionRuntimeCachesOnLogout()

	gw := s.mqttGateway.(*testMqttGateway)
	if gw.resetCnt != 1 {
		t.Fatalf("expected mqtt gateway reset attempt, got %d", gw.resetCnt)
	}
}

func TestClearConnectionRuntimeCachesOnLogoutRemovesSessionBoundFiles(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.yaml")
	s := &supervisor{
		cfg: config{
			runtimeDir: tempDir,
			configPath: configPath,
		},
		runtimeCache: newRuntimeCacheStore(filepath.Join(tempDir, "runtime-cache.json")),
		mqttGateway:  &testMqttGateway{},
	}
	r := &routeResolver{s: s}
	s.routeResolver = r

	for _, path := range []string{
		filepath.Join(tempDir, "auth-session.json"),
		filepath.Join(tempDir, "host-runtime.json"),
		filepath.Join(tempDir, "host-connect-status.json"),
		filepath.Join(tempDir, "core-config.generated.yaml"),
		filepath.Join(tempDir, "core-config.last-good.yaml"),
		filepath.Join(tempDir, "core-runtime-config.json"),
		filepath.Join(tempDir, "selected-acc-device.json"),
		filepath.Join(tempDir, "acc-route-cache.json"),
		filepath.Join(tempDir, "edge-acc-config.json"),
		filepath.Join(tempDir, "vnetip-mapping.json"),
		filepath.Join(tempDir, "message-pull-hostname.json"),
		filepath.Join(tempDir, "connect-payload.json"),
		filepath.Join(tempDir, "fetch-links-success.json"),
		filepath.Join(tempDir, "connect-input.snapshot.json"),
		filepath.Join(tempDir, "dataplane-spec.json"),
		filepath.Join(tempDir, "core-tun-bridge.json"),
	} {
		if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
			t.Fatalf("write legacy session file %s: %v", path, err)
		}
	}
	if err := os.WriteFile(configPath, []byte("old-config"), 0o644); err != nil {
		t.Fatalf("write active core config: %v", err)
	}
	if err := s.runtimeCache.Ensure(); err != nil {
		t.Fatalf("ensure runtime cache: %v", err)
	}

	s.clearConnectionRuntimeCachesOnLogout()

	for _, path := range []string{
		filepath.Join(tempDir, "auth-session.json"),
		filepath.Join(tempDir, "runtime-cache.json"),
		filepath.Join(tempDir, "host-runtime.json"),
		filepath.Join(tempDir, "host-connect-status.json"),
		filepath.Join(tempDir, "core-config.generated.yaml"),
		filepath.Join(tempDir, "core-config.last-good.yaml"),
		filepath.Join(tempDir, "core-runtime-config.json"),
		filepath.Join(tempDir, "selected-acc-device.json"),
		filepath.Join(tempDir, "acc-route-cache.json"),
		filepath.Join(tempDir, "edge-acc-config.json"),
		filepath.Join(tempDir, "vnetip-mapping.json"),
		filepath.Join(tempDir, "message-pull-hostname.json"),
		filepath.Join(tempDir, "connect-payload.json"),
		filepath.Join(tempDir, "fetch-links-success.json"),
		filepath.Join(tempDir, "connect-input.snapshot.json"),
		filepath.Join(tempDir, "dataplane-spec.json"),
		filepath.Join(tempDir, "core-tun-bridge.json"),
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("expected session-bound file to be removed on logout: path=%s err=%v", path, err)
		}
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read idle config after logout: %v", err)
	}
	if got := string(raw); got != renderIdleCoreConfigYAML() {
		t.Fatalf("expected active core config to be reset to idle on logout, got %q", got)
	}
}

func TestClearConnectionRuntimeCachesOnLogoutClearsAndroidDataplaneResidue(t *testing.T) {
	tempFile, err := os.CreateTemp(t.TempDir(), "android-tun-*")
	if err != nil {
		t.Fatalf("create temp tun file: %v", err)
	}
	s := &supervisor{
		androidTunFD:   123,
		androidTunHold: tempFile,
		lastAttachedDataplaneSpec: &dataplaneSpec{
			Hash: "old-hash",
		},
		mqttGateway: &testMqttGateway{},
	}

	s.clearConnectionRuntimeCachesOnLogout()

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.androidTunFD != -1 {
		t.Fatalf("expected androidTunFD to be reset, got %d", s.androidTunFD)
	}
	if s.androidTunHold != nil {
		t.Fatal("expected androidTunHold to be cleared")
	}
	if s.lastAttachedDataplaneSpec != nil {
		t.Fatal("expected lastAttachedDataplaneSpec to be cleared")
	}
}

func TestHandleAuthSessionChangedOnLogoutDisconnectsAndPurgesArtifacts(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.yaml")
	s := &supervisor{
		cfg: config{
			runtimeDir: tempDir,
			configPath: configPath,
		},
		connState:     "CONNECTED",
		connectWaitCh: make(chan struct{}, 1),
		runtimeCache:  newRuntimeCacheStore(filepath.Join(tempDir, "runtime-cache.json")),
		mqttGateway:   &testMqttGateway{},
	}
	s.routeResolver = &routeResolver{s: s}
	if err := os.WriteFile(filepath.Join(tempDir, "host-runtime.json"), []byte("{}"), 0o644); err != nil {
		t.Fatalf("write host-runtime: %v", err)
	}
	if err := os.WriteFile(configPath, []byte("connected-config"), 0o644); err != nil {
		t.Fatalf("write configPath: %v", err)
	}

	s.handleAuthSessionChanged(false)

	if got := s.getConnectStatus().State; got != "DISCONNECTED" {
		t.Fatalf("expected logout to force disconnected state, got %q", got)
	}
	if _, err := os.Stat(filepath.Join(tempDir, "host-runtime.json")); !os.IsNotExist(err) {
		t.Fatalf("expected account-scoped runtime artifact to be purged on logout, err=%v", err)
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read configPath after logout: %v", err)
	}
	if string(raw) != renderIdleCoreConfigYAML() {
		t.Fatalf("expected configPath to be reset to idle on logout")
	}
}

func TestHandleAuthSessionChangedAccountSwitchClearsPreviousAccountPendingResidue(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.yaml")
	now := time.Now()
	gw := &testMqttGateway{}
	s := &supervisor{
		cfg: config{
			runtimeDir: tempDir,
			configPath: configPath,
		},
		authGateway:                 &authGateway{},
		connState:                   "CONNECTED_CONTROL",
		connError:                   "route pending: no_export_sn_from_acc",
		connErrorCode:               "ROUTE_TABLE_PENDING",
		registeredSerial:            "serial-a",
		localSN:                     "local-a",
		cloudSN:                     "cloud-a",
		lastMQTTIdentityFingerprint: "fp-account-a",
		lastMQTTIdentitySyncedAt:    now,
		lastWarmupPendingReason:     "no_export_sn_from_acc",
		lastWarmupPendingAt:         now,
		lastWarmupPendingAttempts:   2,
		lastConnectionWarmupHint:    "rerun:no_export_sn_from_acc",
		connectionWarmupPending:     true,
		warmupPendingAttempts: map[string]int{
			"no_export_sn_from_acc": 2,
		},
		connectionSnapshot: connectionSnapshot{
			Identity: connectionSnapshotIdentity{
				RegisteredSerial: "serial-a",
				LocalSN:          "local-a",
				CloudSN:          "cloud-a",
				UpdatedAt:        now,
			},
			ACC: connectionSnapshotACC{
				SelectedSN: "sn-a",
				SelectedAt: now,
				UpdatedAt:  now,
			},
			Warmup: connectionSnapshotWarmup{
				PendingReason: "no_export_sn_from_acc",
				Hint:          "rerun:no_export_sn_from_acc",
				UpdatedAt:     now,
			},
		},
		runtimeCache: newRuntimeCacheStore(filepath.Join(tempDir, "runtime-cache.json")),
		mqttGateway:  gw,
	}
	s.routeResolver = newRouteResolver(s, nil)
	s.routeResolver.selectedAccMu.Lock()
	s.routeResolver.selectedAccSN = "sn-a"
	s.routeResolver.selectedAccAt = now
	s.routeResolver.selectedAccMu.Unlock()
	s.routeResolver.accMu.Lock()
	s.routeResolver.accConfig = testACCConfigWithPrimarySN("sn-a")
	s.routeResolver.accMu.Unlock()
	s.routeResolver.vnetMu.Lock()
	s.routeResolver.vnetConfig = edgeVNetIPUpdate{
		ExportEdge: []edgeVNetIPExport{{Serial: "sn-a", Code: "HK"}},
	}
	s.routeResolver.vnetMu.Unlock()
	s.routeResolver.lastGoodRouteMu.Lock()
	s.routeResolver.lastGoodRoutes["sn-a"] = persistedACCRouteState{
		RegisteredSerial: "serial-a",
		SN:               "sn-a",
		NEL:              "19.13.0",
		Route40:          19923152,
		RouteLabel:       19923152,
		RouteSource:      "acc-route-cache",
		UpdatedAt:        now,
	}
	s.routeResolver.lastGoodRouteMu.Unlock()
	if err := os.WriteFile(configPath, []byte("account-a-config"), 0o644); err != nil {
		t.Fatalf("write account a config: %v", err)
	}

	s.handleAuthSessionChanged(false)
	s.authGateway.session = authSession{AccessToken: "account-b-token", ExpireAt: time.Now().Add(time.Minute)}
	s.handleAuthSessionChanged(true)
	defer s.clearScheduledConnectionInputsWarmup()

	if gw.resetCnt != 1 {
		t.Fatalf("expected mqtt reset during account switch, got %d", gw.resetCnt)
	}
	if got := s.getConnectStatus().State; got != "DISCONNECTED" {
		t.Fatalf("expected logout to leave state disconnected before next connect, got %q", got)
	}

	sn, at := s.routeResolver.GetSelectedACCSN()
	if sn != "" || !at.IsZero() {
		t.Fatalf("expected selected ACC residue to be cleared, got sn=%q at=%v", sn, at)
	}
	if catalog, defaultSN := s.routeResolver.buildACCDeviceCatalog(); len(catalog) != 0 || defaultSN != "" {
		t.Fatalf("expected previous-account ACC catalog to be cleared, got catalog=%d defaultSN=%q", len(catalog), defaultSN)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.registeredSerial != "" || s.localSN != "" || s.cloudSN != "" {
		t.Fatalf("expected previous-account identity state to be cleared")
	}
	if s.lastMQTTIdentityFingerprint != "" || !s.lastMQTTIdentitySyncedAt.IsZero() {
		t.Fatalf("expected previous-account mqtt residue to be cleared")
	}
	if s.lastWarmupPendingReason != "" || !s.lastWarmupPendingAt.IsZero() || s.lastWarmupPendingAttempts != 0 {
		t.Fatalf("expected previous-account pending route residue to be cleared")
	}
	if len(s.warmupPendingAttempts) != 0 {
		t.Fatalf("expected previous-account warmup attempts to be cleared")
	}
	if s.connectionWarmupPending {
		t.Fatalf("expected pending rerun flag to stay cleared after account switch")
	}
	if s.connectionSnapshot.Identity.RegisteredSerial != "" || s.connectionSnapshot.ACC.SelectedSN != "" || s.connectionSnapshot.Warmup.PendingReason != "" {
		t.Fatalf("expected previous-account connection snapshot residue to be cleared, got %+v", s.connectionSnapshot)
	}
	if s.scheduledWarmupTimer == nil {
		t.Fatalf("expected next-account login to schedule fresh session-ready warmup")
	}
	if s.scheduledWarmupReason != "session-ready" {
		t.Fatalf("expected next-account warmup reason to restart from session-ready, got %q", s.scheduledWarmupReason)
	}
}

func TestHandleAuthSessionTransitionSessionReplacementClearsPreviousAccountPendingResidue(t *testing.T) {
	tempDir := t.TempDir()
	sessionPath := filepath.Join(tempDir, "auth-session.json")
	configPath := filepath.Join(tempDir, "config.yaml")
	now := time.Now()
	gw := &testMqttGateway{}
	s := &supervisor{
		cfg: config{
			runtimeDir: tempDir,
			configPath: configPath,
		},
		authGateway:                 &authGateway{session: authSession{AccessToken: "token-b"}},
		connState:                   "CONNECTED_CONTROL",
		connError:                   "route pending: no_export_sn_from_acc",
		connErrorCode:               "ROUTE_TABLE_PENDING",
		registeredSerial:            "serial-a",
		localSN:                     "local-a",
		cloudSN:                     "cloud-a",
		lastMQTTIdentityFingerprint: "fp-account-a",
		lastMQTTIdentitySyncedAt:    now,
		lastWarmupPendingReason:     "no_export_sn_from_acc",
		lastWarmupPendingAt:         now,
		lastWarmupPendingAttempts:   2,
		lastConnectionWarmupHint:    "rerun:no_export_sn_from_acc",
		connectionWarmupPending:     true,
		warmupPendingAttempts: map[string]int{
			"no_export_sn_from_acc": 2,
		},
		runtimeCache: newRuntimeCacheStore(filepath.Join(tempDir, "runtime-cache.json")),
		mqttGateway:  gw,
	}
	s.routeResolver = newRouteResolver(s, nil)
	s.routeResolver.selectedAccMu.Lock()
	s.routeResolver.selectedAccSN = "sn-a"
	s.routeResolver.selectedAccAt = now
	s.routeResolver.selectedAccMu.Unlock()
	if err := os.WriteFile(sessionPath, []byte(`{"accessToken":"token-b"}`), 0o600); err != nil {
		t.Fatalf("write current auth session file: %v", err)
	}
	if err := os.WriteFile(configPath, []byte("account-a-config"), 0o644); err != nil {
		t.Fatalf("write account a config: %v", err)
	}

	s.handleAuthSessionTransition(authSessionChange{
		PrevHasSession:  true,
		HasSession:      true,
		PrevFingerprint: "fingerprint-a",
		NextFingerprint: "fingerprint-b",
		SessionReplaced: true,
	})
	defer s.clearScheduledConnectionInputsWarmup()

	if gw.resetCnt != 1 {
		t.Fatalf("expected mqtt reset during session replacement, got %d", gw.resetCnt)
	}
	if _, err := os.Stat(sessionPath); err != nil {
		t.Fatalf("expected current auth session file to survive session replacement, got %v", err)
	}
	if got := s.getConnectStatus().State; got != "DISCONNECTED" {
		t.Fatalf("expected replacement to leave state disconnected before reconnect, got %q", got)
	}
	if sn, at := s.routeResolver.GetSelectedACCSN(); sn != "" || !at.IsZero() {
		t.Fatalf("expected selected ACC residue to be cleared after replacement, got sn=%q at=%v", sn, at)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastMQTTIdentityFingerprint != "" {
		t.Fatalf("expected previous-account mqtt residue to be cleared")
	}
	if s.scheduledWarmupTimer == nil || s.scheduledWarmupReason != "session-ready" {
		t.Fatalf("expected fresh session-ready warmup after replacement, got timer=%v reason=%q", s.scheduledWarmupTimer != nil, s.scheduledWarmupReason)
	}
}

func TestSyncMQTTGatewayIdentitySkipsDuplicateHealthyIdentity(t *testing.T) {
	gw := &testMqttGateway{
		healthResult: mqttgateway.HealthSnapshot{
			BrokerConnected: true,
			ActiveDeviceID:  "local-sn",
		},
	}
	s := &supervisor{
		mqttGateway: gw,
		localSN:     "local-sn",
		cloudSN:     "cloud-sn",
	}

	req := mqttgateway.IdentityRequest{
		SN:        "local-sn",
		DeviceID:  "local-sn",
		CloudSN:   "cloud-sn",
		TopicType: "js",
		ExitTopic: "jsExit",
	}
	s.lastMQTTIdentityFingerprint = computeMQTTIdentityFingerprint(req)

	if err := s.syncMQTTGatewayIdentity(nil); err != nil {
		t.Fatalf("syncMQTTGatewayIdentity returned error: %v", err)
	}
	if gw.setIdentityCnt != 0 {
		t.Fatalf("expected duplicate healthy identity sync to be skipped")
	}
}

func TestSyncMQTTGatewayIdentityCallsSetIdentityWhenFingerprintChanges(t *testing.T) {
	gw := &testMqttGateway{
		healthResult: mqttgateway.HealthSnapshot{
			BrokerConnected: true,
			ActiveDeviceID:  "other-device",
		},
	}
	s := &supervisor{
		mqttGateway: gw,
		localSN:     "local-sn",
		cloudSN:     "cloud-sn",
	}

	if err := s.syncMQTTGatewayIdentity(nil); err != nil {
		t.Fatalf("syncMQTTGatewayIdentity returned error: %v", err)
	}
	if gw.setIdentityCnt != 1 {
		t.Fatalf("expected identity sync to call SetIdentity, got %d", gw.setIdentityCnt)
	}
	if got := strings.TrimSpace(s.lastMQTTIdentityFingerprint); got == "" {
		t.Fatalf("expected identity fingerprint to be persisted after sync")
	}
}

func TestSyncMQTTGatewayIdentityRejectsMissingRegisteredDevice(t *testing.T) {
	gw := &testMqttGateway{}
	s := &supervisor{
		mqttGateway: gw,
		cfg:         config{ctrlSerial: "stale-config-serial"},
	}

	if err := s.syncMQTTGatewayIdentity(nil); err == nil {
		t.Fatal("expected identity sync to reject a missing registered device")
	}
	if gw.setIdentityCnt != 0 {
		t.Fatalf("missing registered device must not create an MQTT identity, calls=%d", gw.setIdentityCnt)
	}
}

func TestGetLocalSNForMQTTUsesRegisteredRuntimeIdentityOnly(t *testing.T) {
	s := &supervisor{}
	if got := s.getLocalSNForMQTT(); got != "" {
		t.Fatalf("expected no MQTT identity before registration, got %q", got)
	}

	s.localSN = "registered-device"
	s.cfg.ctrlSerial = "stale-config-device"
	if got := s.getLocalSNForMQTT(); got != "registered-device" {
		t.Fatalf("expected authenticated runtime identity, got %q", got)
	}
	if got, _ := resolveLocalSN(""); got != "" {
		t.Fatalf("expected empty serial to remain empty, got %q", got)
	}
}

func TestApplyMQTTHealthSnapshotDoesNotChangeDataPlaneState(t *testing.T) {
	s := &supervisor{
		manifest:  filepath.Join(t.TempDir(), "host-runtime.json"),
		state:     stateRunning,
		connState: "CONNECTED",
		bootstrap: bootstrapStatus{
			HostAPIReady: true,
			CoreReady:    true,
			Ready:        true,
			Phase:        "READY",
		},
	}

	s.applyMQTTHealthSnapshot(mqttgateway.HealthSnapshot{
		BrokerConnected:   true,
		ProtocolClientID:  "device-a_jsEc_js",
		SessionGeneration: 1,
	})
	if !s.bootstrap.MQTTReady {
		t.Fatal("expected MQTT ready after broker connect")
	}
	if s.connState != "CONNECTED" || s.state != stateRunning {
		t.Fatalf("MQTT update changed data-plane state: conn=%s host=%s", s.connState, s.state)
	}
	manifest, err := os.ReadFile(s.manifest)
	if err != nil {
		t.Fatalf("read connected manifest: %v", err)
	}
	if !strings.Contains(string(manifest), `"mqttReady": true`) {
		t.Fatalf("connected manifest did not persist mqttReady=true: %s", manifest)
	}

	s.applyMQTTHealthSnapshot(mqttgateway.HealthSnapshot{BrokerConnected: false})
	if s.bootstrap.MQTTReady {
		t.Fatal("expected MQTT not ready after connection loss")
	}
	if s.connState != "CONNECTED" || s.state != stateRunning {
		t.Fatalf("MQTT loss changed data-plane state: conn=%s host=%s", s.connState, s.state)
	}
	manifest, err = os.ReadFile(s.manifest)
	if err != nil {
		t.Fatalf("read disconnected manifest: %v", err)
	}
	if !strings.Contains(string(manifest), `"mqttReady": false`) {
		t.Fatalf("disconnected manifest did not persist mqttReady=false: %s", manifest)
	}
}

func TestIsDataPlaneApplyCandidateState(t *testing.T) {
	cases := []struct {
		state string
		code  string
		want  bool
	}{
		{state: "IDLE", code: "", want: false},
		{state: "DISCONNECTED", code: "", want: false},
		{state: "DEGRADED", code: "CORE_APPLY", want: false},
		{state: "CONNECTED", code: "", want: true},
		{state: "APPLYING_CORE_CONFIG", code: "", want: true},
		{state: "DATA_PLANE_CONNECTING", code: "", want: true},
		{state: "CONNECTED_CONTROL", code: "ROUTE_TABLE_PENDING", want: true},
		{state: "ROUTE_TABLE_SYNCING", code: "ROUTE_TABLE_PENDING", want: true},
		{state: "IDLE", code: "ROUTE_TABLE_PENDING", want: false},
	}

	for _, tc := range cases {
		if got := isDataPlaneApplyCandidateState(tc.state, tc.code); got != tc.want {
			t.Fatalf("state=%s code=%s got=%t want=%t", tc.state, tc.code, got, tc.want)
		}
	}
}

func TestTryApplyDataPlaneAfterACCPushSkipsWhenIdle(t *testing.T) {
	s := &supervisor{
		connState: "IDLE",
		lastLinksPayload: map[string]any{
			"Links": []any{map[string]any{"Name": "nc"}},
		},
		lastNELRaw: "19.13.0",
	}

	if err := s.tryApplyDataPlaneAfterACCPush(); err != nil {
		t.Fatalf("expected idle apply to be skipped without error, got %v", err)
	}
}

func TestTryApplyDataPlaneAfterACCPushMarksPendingWhileConnectInProgress(t *testing.T) {
	s := &supervisor{
		connState:             "APPLYING_CORE_CONFIG",
		connectInProgress:     true,
		dataPlaneApplyRunning: true,
	}

	if err := s.tryApplyDataPlaneAfterACCPush(); err != nil {
		t.Fatalf("expected in-flight connect apply to defer without error, got %v", err)
	}
	if !s.dataPlaneApplyPending {
		t.Fatal("expected acc-push during connect to mark pending apply")
	}
}

func TestWaitForInitialBlackWhitePolicyWaitsUntilPayloadReady(t *testing.T) {
	s := &supervisor{
		cfg:                 config{runtimeDir: t.TempDir()},
		connectWaitCh:       make(chan struct{}, 1),
		connectStatusWaitCh: make(chan struct{}),
	}

	done := make(chan error, 1)
	go func() {
		done <- s.waitForInitialBlackWhitePolicy(time.Second)
	}()

	time.Sleep(20 * time.Millisecond)
	if s.blackWhitePolicyReady() {
		t.Fatal("blackwhite policy should not be ready before payload")
	}
	if !s.setBlackWhitePolicyPayload(map[string]any{"runtimePolicy": map[string]any{"whiteIp": []any{"1.1.1.1"}}}, runtimePolicyRules{}) {
		t.Fatal("expected blackwhite payload to be stored")
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("waitForInitialBlackWhitePolicy returned err = %v, want nil", err)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for blackwhite policy waiter")
	}
}
