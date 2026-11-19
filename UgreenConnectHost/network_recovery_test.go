package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCoreGLXRecoveryTrackerObservesReconnectLifecycle(t *testing.T) {
	tracker := coreGLXRecoveryTracker{}
	if event := tracker.observe(testCoreGLXSnapshot(4, "session_ready", true, false)); event.Kind != coreGLXRecoveryNone {
		t.Fatalf("initial observation event=%+v want none", event)
	}

	event := tracker.observe(testCoreGLXSnapshot(5, "reconnecting", false, true))
	if event.Kind != coreGLXRecoveryStarted || event.Generation != 5 {
		t.Fatalf("reconnecting event=%+v", event)
	}
	if event := tracker.observe(testCoreGLXSnapshot(5, "reconnecting", false, true)); event.Kind != coreGLXRecoveryNone {
		t.Fatalf("duplicate reconnecting event=%+v want none", event)
	}

	event = tracker.observe(testCoreGLXSnapshot(5, "session_ready", true, false))
	if event.Kind != coreGLXRecoveryReady || event.Generation != 5 {
		t.Fatalf("ready event=%+v", event)
	}
	if event := tracker.observe(testCoreGLXSnapshot(5, "session_ready", true, false)); event.Kind != coreGLXRecoveryNone {
		t.Fatalf("duplicate ready event=%+v want none", event)
	}
}

func TestCoreGLXRecoveryTrackerDetectsRecoveryBetweenPolls(t *testing.T) {
	tracker := coreGLXRecoveryTracker{}
	tracker.observe(testCoreGLXSnapshot(10, "session_ready", true, false))

	event := tracker.observe(testCoreGLXSnapshot(11, "session_ready", true, false))
	if event.Kind != coreGLXRecoveryReady || event.Generation != 11 {
		t.Fatalf("fast recovery event=%+v", event)
	}
}

func TestCoreGLXRecoveryTrackerHandlesWriteErrorWithoutGenerationChange(t *testing.T) {
	tracker := coreGLXRecoveryTracker{}
	tracker.observe(testCoreGLXSnapshot(20, "session_ready", true, false))

	event := tracker.observe(testCoreGLXSnapshot(20, "reconnecting", false, true))
	if event.Kind != coreGLXRecoveryStarted {
		t.Fatalf("write-error recovery event=%+v", event)
	}
	event = tracker.observe(testCoreGLXSnapshot(20, "session_ready", true, false))
	if event.Kind != coreGLXRecoveryReady {
		t.Fatalf("write-error recovered event=%+v", event)
	}
}

func TestRuntimeReadinessDistinguishesBootstrapAndDataPlane(t *testing.T) {
	tests := []struct {
		state          string
		bootstrapReady bool
		wantRuntime    bool
		wantDataPlane  bool
	}{
		{state: "IDLE", bootstrapReady: true, wantRuntime: true, wantDataPlane: false},
		{state: "CONNECTED", bootstrapReady: true, wantRuntime: true, wantDataPlane: true},
		{state: "NETWORK_REBINDING", bootstrapReady: true, wantRuntime: false, wantDataPlane: false},
		{state: "WHITE_DNS_REFRESHING", bootstrapReady: true, wantRuntime: false, wantDataPlane: false},
		{state: "DEGRADED", bootstrapReady: true, wantRuntime: false, wantDataPlane: false},
		{state: "CONNECTED", bootstrapReady: false, wantRuntime: false, wantDataPlane: true},
	}
	for _, tt := range tests {
		if got := runtimeReadyForConnection(tt.bootstrapReady, tt.state); got != tt.wantRuntime {
			t.Errorf("runtimeReadyForConnection(%t, %q)=%t want %t", tt.bootstrapReady, tt.state, got, tt.wantRuntime)
		}
		if got := dataPlaneReadyForConnection(tt.state); got != tt.wantDataPlane {
			t.Errorf("dataPlaneReadyForConnection(%q)=%t want %t", tt.state, got, tt.wantDataPlane)
		}
	}
}

func TestCoreGLXRecoveryDeadlineExceeded(t *testing.T) {
	startedAt := time.Now()
	if coreGLXRecoveryDeadlineExceeded(startedAt, startedAt.Add(coreGLXRecoveryFailureDeadline-time.Millisecond), true, false) {
		t.Fatal("recovery failed before deadline")
	}
	if !coreGLXRecoveryDeadlineExceeded(startedAt, startedAt.Add(coreGLXRecoveryFailureDeadline), true, false) {
		t.Fatal("recovery did not fail at deadline")
	}
	if coreGLXRecoveryDeadlineExceeded(startedAt, startedAt.Add(coreGLXRecoveryFailureDeadline), false, false) {
		t.Fatal("ready session was marked failed")
	}
	if coreGLXRecoveryDeadlineExceeded(startedAt, startedAt.Add(coreGLXRecoveryFailureDeadline), true, true) {
		t.Fatal("recovery failure was reported twice")
	}
}

func TestHandleCoreGLXRecoveryReadyForceRefreshesWhiteDNS(t *testing.T) {
	dir := t.TempDir()
	s := &supervisor{
		cfg:                  config{runtimeDir: dir},
		desiredRunning:       true,
		connState:            "CONNECTED",
		connectionGeneration: 7,
		bootstrap:            bootstrapStatus{Ready: true},
	}
	coordinator := newWhiteDomainRefreshCoordinator()
	defer coordinator.stop()
	s.whiteDomainRefreshCoordinator = coordinator
	candidate := testWhiteDomainCandidate("www.google.com", "US", "us-sn", 44)
	resolveCalls := 0
	resolver := func(_ context.Context, candidate accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
		resolveCalls++
		if resolveCalls == 1 {
			return testWhiteDomainResult(candidate, "8.8.8.8", 300), nil
		}
		return testWhiteDomainResult(candidate, "8.8.4.4", 300), nil
	}
	state := coordinator.resolve(context.Background(), 7, []accWhiteDomainCandidate{candidate}, resolver, s.isConnectionGenerationCurrent, func(updated accWhiteDomainPoolState) {
		s.writeACCWhiteDomainIPPoolSnapshot(updated)
	}, nil)
	s.writeACCWhiteDomainIPPoolSnapshot(state)

	s.handleCoreGLXRecoveryReady(context.Background(), 7, coreGLXRecoveryEvent{Kind: coreGLXRecoveryReady, Generation: 3, Reason: "test-network-change"})

	if resolveCalls != 2 {
		t.Fatalf("protected whiteDns resolve calls=%d want 2", resolveCalls)
	}
	if s.connState != "CONNECTED" || s.connErrorCode != "" {
		t.Fatalf("connection state=%s code=%s", s.connState, s.connErrorCode)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "acc-white-domain-ip-pool.json"))
	if err != nil {
		t.Fatalf("read white-domain snapshot: %v", err)
	}
	var snapshot struct {
		Rules []struct {
			CIDR string `json:"cidr"`
		} `json:"rules"`
	}
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatalf("decode white-domain snapshot: %v", err)
	}
	if len(snapshot.Rules) != 1 || snapshot.Rules[0].CIDR != "8.8.4.4/32" {
		t.Fatalf("refreshed white-domain rules=%+v", snapshot.Rules)
	}

	s.handleCoreGLXRecoveryReady(context.Background(), 7, coreGLXRecoveryEvent{Kind: coreGLXRecoveryReady, Generation: 3, Reason: "duplicate-bfd-ready"})
	if resolveCalls != 2 {
		t.Fatalf("duplicate generation refreshed whiteDns: resolve calls=%d want 2", resolveCalls)
	}
}

func TestHandleCoreGLXRecoveryReadyDoesNotHideWhiteDNSApplyFailure(t *testing.T) {
	dir := t.TempDir()
	s := &supervisor{
		cfg:                  config{runtimeDir: dir},
		desiredRunning:       true,
		connState:            "CONNECTED",
		connectionGeneration: 8,
		bootstrap:            bootstrapStatus{Ready: true},
	}
	coordinator := newWhiteDomainRefreshCoordinator()
	defer coordinator.stop()
	s.whiteDomainRefreshCoordinator = coordinator
	candidate := testWhiteDomainCandidate("www.google.com", "US", "us-sn", 45)
	resolveCalls := 0
	resolver := func(_ context.Context, candidate accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
		resolveCalls++
		if resolveCalls == 1 {
			return testWhiteDomainResult(candidate, "8.8.8.8", 300), nil
		}
		return testWhiteDomainResult(candidate, "8.8.4.4", 300), nil
	}
	state := coordinator.resolve(context.Background(), 8, []accWhiteDomainCandidate{candidate}, resolver, s.isConnectionGenerationCurrent, func(updated accWhiteDomainPoolState) {
		s.writeACCWhiteDomainIPPoolSnapshot(updated)
	}, func() error {
		return errors.New("injected dynamic route apply failure")
	})
	s.writeACCWhiteDomainIPPoolSnapshot(state)

	s.handleCoreGLXRecoveryReady(context.Background(), 8, coreGLXRecoveryEvent{Kind: coreGLXRecoveryReady, Generation: 4})

	if s.connState != "DEGRADED" || s.connErrorCode != "WHITE_DNS_ROUTE_APPLY_FAILED" {
		t.Fatalf("connection state=%s code=%s error=%s", s.connState, s.connErrorCode, s.connError)
	}
}

func TestHandleCoreGLXRecoveryReadyFlowL3DoesNotRefreshHostWhiteDNS(t *testing.T) {
	s := &supervisor{
		cfg:                  config{glxDataPayloadMode: "flow_over_l3"},
		desiredRunning:       true,
		connState:            "CONNECTED",
		connectionGeneration: 9,
		bootstrap:            bootstrapStatus{Ready: true},
	}
	coordinator := newWhiteDomainRefreshCoordinator()
	defer coordinator.stop()
	s.whiteDomainRefreshCoordinator = coordinator
	candidate := testWhiteDomainCandidate("www.google.com", "US", "us-sn", 46)
	resolveCalls := 0
	resolver := func(_ context.Context, candidate accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
		resolveCalls++
		return testWhiteDomainResult(candidate, "8.8.8.8", 300), nil
	}
	coordinator.resolve(context.Background(), 9, []accWhiteDomainCandidate{candidate}, resolver, s.isConnectionGenerationCurrent, nil, nil)

	s.handleCoreGLXRecoveryReady(context.Background(), 9, coreGLXRecoveryEvent{Kind: coreGLXRecoveryReady, Generation: 5})

	if resolveCalls != 1 {
		t.Fatalf("FlowL3 network recovery refreshed legacy Host whiteDns: resolve calls=%d want 1", resolveCalls)
	}
	if s.connState != "CONNECTED" || s.connErrorCode != "" {
		t.Fatalf("connection state=%s code=%s", s.connState, s.connErrorCode)
	}
	if s.lastWhiteDNSRecoveryGeneration != 5 {
		t.Fatalf("recovery generation=%d want 5", s.lastWhiteDNSRecoveryGeneration)
	}
}

func testCoreGLXSnapshot(generation uint64, phase string, ready, recovering bool) *coreGLXRuntimeSnapshot {
	return &coreGLXRuntimeSnapshot{
		HasDataPlane:      boolPointer(true),
		Ready:             boolPointer(ready),
		Phase:             stringPointer(phase),
		NetworkGeneration: generation,
		PrimarySession: &coreGLXPrimarySession{
			RecoveryInFlight:   recovering,
			NetworkGeneration:  generation,
			LastRecoveryReason: "test",
		},
	}
}

func boolPointer(value bool) *bool       { return &value }
func stringPointer(value string) *string { return &value }
