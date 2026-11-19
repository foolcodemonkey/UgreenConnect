package main

import (
	"path/filepath"
	"testing"
	"time"
)

func TestDisconnectInvalidatesConnectionGenerationAndRouteFinalize(t *testing.T) {
	s := &supervisor{
		cfg: config{
			runtimeDir: t.TempDir(),
		},
		connState:            "ROUTE_TABLE_SYNCING",
		connErrorCode:        "ROUTE_TABLE_PENDING",
		connError:            "attempt=8 err=route pending: local nel not ready",
		routeFinalizeRunning: true,
		routeFinalizePending: true,
		routeFinalizePayload: map[string]any{"Links": []any{map[string]any{"Name": "old"}}},
		routeFinalizeNELRaw:  "",
		connectWaitCh:        make(chan struct{}, 1),
	}
	oldGeneration := s.currentConnectionGeneration()

	if err := s.disconnectOrchestrate(); err != nil {
		t.Fatalf("disconnectOrchestrate failed: %v", err)
	}

	if !s.staleConnectionGeneration(oldGeneration) {
		t.Fatalf("expected disconnect to invalidate old connection generation")
	}
	if got := s.getConnectStatus().State; got != "DISCONNECTED" {
		t.Fatalf("expected disconnected state, got %q", got)
	}
	if s.routeFinalizeRunning || s.routeFinalizePending || s.routeFinalizePayload != nil || s.routeFinalizeNELRaw != "" {
		t.Fatalf("expected route finalize state to be cleared")
	}
}

func TestScheduledDataPlaneApplySkipsStaleConnectionGeneration(t *testing.T) {
	dir := t.TempDir()
	s := &supervisor{
		cfg: config{
			runtimeDir: dir,
			configPath: filepath.Join(dir, "config.yaml"),
		},
		connState:        "CONNECTED",
		connectWaitCh:    make(chan struct{}, 1),
		lastLinksPayload: map[string]any{"Links": []any{map[string]any{"Name": "old"}}},
		lastNELRaw:       "22.53.0",
	}

	s.scheduleDataPlaneApply("test-stale-generation", 20*time.Millisecond)
	s.advanceConnectionGeneration()
	time.Sleep(80 * time.Millisecond)

	s.mu.Lock()
	applyRunning := s.dataPlaneApplyRunning
	lastSource := s.lastDataPlaneApplySource
	timer := s.scheduledDataPlaneTimer
	scheduledAt := s.scheduledDataPlaneAt
	scheduledSource := s.scheduledDataPlaneSource
	s.mu.Unlock()
	if applyRunning {
		t.Fatalf("expected stale scheduled apply not to start")
	}
	if got := lastSource; got != "" {
		t.Fatalf("expected stale scheduled apply not to update source, got %q", got)
	}
	if timer != nil || !scheduledAt.IsZero() || scheduledSource != "" {
		t.Fatalf("expected stale scheduled apply to clear scheduling metadata")
	}
}

func TestLogoutInvalidatesScheduledDataPlaneApply(t *testing.T) {
	dir := t.TempDir()
	s := &supervisor{
		cfg: config{
			runtimeDir: dir,
			configPath: filepath.Join(dir, "config.yaml"),
		},
		connState:        "CONNECTED",
		connectWaitCh:    make(chan struct{}, 1),
		lastLinksPayload: map[string]any{"Links": []any{map[string]any{"Name": "old"}}},
		lastNELRaw:       "22.53.0",
	}
	oldGeneration := s.currentConnectionGeneration()

	s.scheduleDataPlaneApply("test-logout-stale-generation", 30*time.Millisecond)
	s.handleAuthSessionTransition(authSessionChange{
		PrevHasSession:  true,
		HasSession:      false,
		PrevFingerprint: "fingerprint-a",
	})
	time.Sleep(80 * time.Millisecond)

	if !s.staleConnectionGeneration(oldGeneration) {
		t.Fatalf("expected logout to invalidate old connection generation")
	}
	if got := s.getConnectStatus().State; got != "DISCONNECTED" {
		t.Fatalf("expected logout cleanup to leave state disconnected, got %q", got)
	}
	if s.dataPlaneApplyRunning || s.dataPlaneApplyPending {
		t.Fatalf("expected logout cleanup to clear data-plane apply state")
	}
	if got := s.lastDataPlaneApplySource; got != "" {
		t.Fatalf("expected stale logout apply not to update source, got %q", got)
	}
	if s.scheduledDataPlaneTimer != nil || !s.scheduledDataPlaneAt.IsZero() || s.scheduledDataPlaneSource != "" {
		t.Fatalf("expected logout cleanup to clear scheduled apply metadata")
	}
}

func TestSessionReplacementInvalidatesScheduledDataPlaneApply(t *testing.T) {
	dir := t.TempDir()
	s := &supervisor{
		cfg: config{
			runtimeDir: dir,
			configPath: filepath.Join(dir, "config.yaml"),
		},
		connState:        "CONNECTED",
		connectWaitCh:    make(chan struct{}, 1),
		lastLinksPayload: map[string]any{"Links": []any{map[string]any{"Name": "old"}}},
		lastNELRaw:       "22.53.0",
	}
	oldGeneration := s.currentConnectionGeneration()

	s.scheduleDataPlaneApply("test-replacement-stale-generation", 30*time.Millisecond)
	s.handleAuthSessionTransition(authSessionChange{
		PrevHasSession:  true,
		HasSession:      true,
		PrevFingerprint: "fingerprint-a",
		NextFingerprint: "fingerprint-b",
		SessionReplaced: true,
	})
	defer s.clearScheduledConnectionInputsWarmup()
	time.Sleep(80 * time.Millisecond)

	if !s.staleConnectionGeneration(oldGeneration) {
		t.Fatalf("expected session replacement to invalidate old connection generation")
	}
	if got := s.getConnectStatus().State; got != "DISCONNECTED" {
		t.Fatalf("expected session replacement cleanup to leave state disconnected, got %q", got)
	}
	if s.dataPlaneApplyRunning || s.dataPlaneApplyPending {
		t.Fatalf("expected session replacement cleanup to clear data-plane apply state")
	}
	if got := s.lastDataPlaneApplySource; got != "" {
		t.Fatalf("expected stale replacement apply not to update source, got %q", got)
	}
	if s.scheduledDataPlaneTimer != nil || !s.scheduledDataPlaneAt.IsZero() || s.scheduledDataPlaneSource != "" {
		t.Fatalf("expected session replacement cleanup to clear scheduled apply metadata")
	}
}
