package main

import (
	"testing"
	"time"
)

func TestConnectStatusLockedExposesLocalNELPendingMetadata(t *testing.T) {
	s := &supervisor{
		connState:          "CONNECTED_CONTROL",
		connErrorCode:      "LOCAL_NEL_PENDING",
		connError:          "waiting for local NEL before route finalize",
		localNELInProgress: true,
	}

	status := s.connectStatusLocked()

	if status.State != "CONNECTED_CONTROL" {
		t.Fatalf("expected state CONNECTED_CONTROL, got %q", status.State)
	}
	if status.ErrorCode != "LOCAL_NEL_PENDING" {
		t.Fatalf("expected errorCode LOCAL_NEL_PENDING, got %q", status.ErrorCode)
	}
	if status.ErrorMessage != "waiting for local NEL before route finalize" {
		t.Fatalf("unexpected errorMessage: %q", status.ErrorMessage)
	}
	if !status.Connecting {
		t.Fatal("expected connecting to remain true while local NEL is still resolving")
	}
	if status.RouteTableReady {
		t.Fatal("expected routeTableReady to remain false while local NEL is still resolving")
	}
}

func TestRequestDeferredRouteTableFinalizeRerunMarksPendingWithLatestNEL(t *testing.T) {
	s := &supervisor{
		routeFinalizeRunning: true,
		routeFinalizePayload: map[string]any{
			"Links": []any{map[string]any{"name": "nc"}},
		},
	}

	s.startDeferredRouteTableFinalize(map[string]any{
		"Links": []any{map[string]any{"name": "nc"}},
	}, "19.13.0")

	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.routeFinalizePending {
		t.Fatal("expected deferred route finalize rerun to be pending")
	}
	if s.routeFinalizeNELRaw != "19.13.0" {
		t.Fatalf("expected rerun to persist latest local NEL, got %q", s.routeFinalizeNELRaw)
	}
}

func TestWaitForRuntimeControlPlaneReadyWaitsForReadyTransition(t *testing.T) {
	s := &supervisor{
		cfg: config{
			runtimeDir: t.TempDir(),
		},
		connState:           "ROUTE_TABLE_SYNCING",
		connErrorCode:       "ROUTE_TABLE_PENDING",
		connError:           "route table pending",
		connectStatusWaitCh: make(chan struct{}),
	}

	done := make(chan connectStatusData, 1)
	go func() {
		status, ok, message := s.waitForRuntimeControlPlaneReady(2 * time.Second)
		if !ok {
			t.Errorf("expected ready status, got failure: %s", message)
			return
		}
		done <- status
	}()

	select {
	case status := <-done:
		t.Fatalf("wait returned before attach-ready transition: state=%s code=%s", status.State, status.ErrorCode)
	case <-time.After(50 * time.Millisecond):
	}

	s.setConnectState("CONNECTED", "", "")

	select {
	case status := <-done:
		if status.State != "CONNECTED" {
			t.Fatalf("expected ready status, got state=%s code=%s", status.State, status.ErrorCode)
		}
	case <-time.After(time.Second):
		t.Fatal("expected wait to be woken by ready transition")
	}
}

func TestWaitForRuntimeControlPlaneReadyFailsOnTerminalState(t *testing.T) {
	s := &supervisor{
		connState:           "DEGRADED",
		connErrorCode:       "CORE_CONFIG",
		connError:           "core config failed",
		connectStatusWaitCh: make(chan struct{}),
	}

	status, ok, message := s.waitForRuntimeControlPlaneReady(time.Second)
	if ok {
		t.Fatalf("expected terminal failure, got ok state=%s", status.State)
	}
	if message != "core config failed" {
		t.Fatalf("expected failure message from status, got %q", message)
	}
}

func TestRuntimeControlPlaneReadyAcceptsAndroidTunAttachReady(t *testing.T) {
	status := connectStatusData{
		State:                 "CONNECTED_CONTROL",
		AndroidTunAttachReady: true,
	}

	if !runtimeControlPlaneReady(status) {
		t.Fatal("expected android attach-ready control plane to be ready")
	}
}
