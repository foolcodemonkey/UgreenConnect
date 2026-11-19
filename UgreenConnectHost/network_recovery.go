package main

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const (
	coreGLXRecoveryPollInterval    = 500 * time.Millisecond
	coreGLXRecoveryQueryTimeout    = 2 * time.Second
	coreGLXRecoveryFailureDeadline = 15 * time.Second
	whiteDNSRecoveryTimeout        = 15 * time.Second
)

type coreGLXRecoveryEventKind uint8

const (
	coreGLXRecoveryNone coreGLXRecoveryEventKind = iota
	coreGLXRecoveryStarted
	coreGLXRecoveryReady
)

type coreGLXRecoveryEvent struct {
	Kind       coreGLXRecoveryEventKind
	Generation uint64
	Reason     string
}

type coreGLXRecoveryTracker struct {
	initialized    bool
	lastGeneration uint64
	recovering     bool
}

func (t *coreGLXRecoveryTracker) reset() {
	*t = coreGLXRecoveryTracker{}
}

func (t *coreGLXRecoveryTracker) observe(snapshot *coreGLXRuntimeSnapshot) coreGLXRecoveryEvent {
	if snapshot == nil {
		return coreGLXRecoveryEvent{}
	}
	generation := snapshot.NetworkGeneration
	recoveryInFlight := false
	reason := ""
	if snapshot.PrimarySession != nil {
		if generation == 0 {
			generation = snapshot.PrimarySession.NetworkGeneration
		}
		recoveryInFlight = snapshot.PrimarySession.RecoveryInFlight
		reason = strings.TrimSpace(snapshot.PrimarySession.LastRecoveryReason)
	}
	phase := strings.ToLower(coreGLXRuntimePhase(snapshot))
	recovering := recoveryInFlight || phase == "reconnecting"
	ready := coreGLXRuntimeReady(snapshot) && !recovering

	if !t.initialized {
		t.initialized = true
		t.lastGeneration = generation
		t.recovering = recovering
		if recovering {
			return coreGLXRecoveryEvent{Kind: coreGLXRecoveryStarted, Generation: generation, Reason: reason}
		}
		return coreGLXRecoveryEvent{}
	}

	if generation < t.lastGeneration {
		t.lastGeneration = generation
		t.recovering = recovering
		return coreGLXRecoveryEvent{}
	}
	generationChanged := generation > t.lastGeneration
	t.lastGeneration = generation

	if recovering || (generationChanged && !ready) {
		wasRecovering := t.recovering
		t.recovering = true
		if !wasRecovering || generationChanged {
			return coreGLXRecoveryEvent{Kind: coreGLXRecoveryStarted, Generation: generation, Reason: reason}
		}
		return coreGLXRecoveryEvent{}
	}
	if ready && (t.recovering || generationChanged) {
		t.recovering = false
		return coreGLXRecoveryEvent{Kind: coreGLXRecoveryReady, Generation: generation, Reason: reason}
	}
	t.recovering = false
	return coreGLXRecoveryEvent{}
}

func (s *supervisor) startCoreGLXRecoveryMonitor() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.coreRecoveryMonitorCancel != nil || s.shuttingDown {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.coreRecoveryMonitorCancel = cancel
	s.mu.Unlock()

	go s.runCoreGLXRecoveryMonitor(ctx)
}

func (s *supervisor) runCoreGLXRecoveryMonitor(ctx context.Context) {
	ticker := time.NewTicker(coreGLXRecoveryPollInterval)
	defer ticker.Stop()
	tracker := coreGLXRecoveryTracker{}
	var recoveryStartedAt time.Time
	recoveryFailureReported := false

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		eligible, connectionGeneration := s.coreGLXRecoveryMonitorState()
		if !eligible {
			tracker.reset()
			recoveryStartedAt = time.Time{}
			recoveryFailureReported = false
			continue
		}
		s.mu.Lock()
		kind := s.kind
		addr := s.addr
		secret := s.cfg.secret
		s.mu.Unlock()
		snapshot, err := fetchCoreGLXRuntime(kind, addr, secret, coreGLXRecoveryQueryTimeout)
		if err != nil {
			continue
		}
		event := tracker.observe(snapshot)
		switch event.Kind {
		case coreGLXRecoveryStarted:
			recoveryStartedAt = time.Now()
			recoveryFailureReported = false
			s.handleCoreGLXRecoveryStarted(connectionGeneration, event)
		case coreGLXRecoveryReady:
			recoveryStartedAt = time.Time{}
			recoveryFailureReported = false
			s.handleCoreGLXRecoveryReady(ctx, connectionGeneration, event)
		default:
			if coreGLXRecoveryDeadlineExceeded(recoveryStartedAt, time.Now(), tracker.recovering, recoveryFailureReported) {
				recoveryFailureReported = true
				s.handleCoreGLXRecoveryFailed(connectionGeneration, snapshot)
			}
		}
	}
}

func coreGLXRecoveryDeadlineExceeded(startedAt, now time.Time, recovering, alreadyReported bool) bool {
	return recovering && !alreadyReported && !startedAt.IsZero() && !now.Before(startedAt.Add(coreGLXRecoveryFailureDeadline))
}

func (s *supervisor) coreGLXRecoveryMonitorState() (bool, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.shuttingDown || !s.desiredRunning {
		return false, s.connectionGeneration
	}
	return isCoreGLXRecoveryManagedState(s.connState, s.connErrorCode), s.connectionGeneration
}

func isCoreGLXRecoveryManagedState(state, code string) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "CONNECTED", "NETWORK_REBINDING", "WHITE_DNS_REFRESHING":
		return true
	case "DEGRADED":
		switch strings.ToUpper(strings.TrimSpace(code)) {
		case "WHITE_DNS_NOT_READY", "GLX_NETWORK_RECOVERY_FAILED", "DATA_PLANE_NOT_READY":
			return true
		}
	}
	return false
}

func runtimeReadyForConnection(bootstrapReady bool, state string) bool {
	if !bootstrapReady {
		return false
	}
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "DEGRADED", "NC_LINK_FAILED", "NETWORK_REBINDING", "WHITE_DNS_REFRESHING":
		return false
	default:
		return true
	}
}

func dataPlaneReadyForConnection(state string) bool {
	return strings.EqualFold(strings.TrimSpace(state), "CONNECTED")
}

func (s *supervisor) handleCoreGLXRecoveryStarted(connectionGeneration uint64, event coreGLXRecoveryEvent) {
	reason := firstNonEmpty(event.Reason, "physical network changed")
	hostWarnf("core GLX network recovery started: networkGeneration=%d connectionGeneration=%d reason=%s", event.Generation, connectionGeneration, reason)
	s.setNetworkRecoveryState(connectionGeneration, "NETWORK_REBINDING", "NETWORK_CHANGE", reason)
}

func (s *supervisor) handleCoreGLXRecoveryFailed(connectionGeneration uint64, snapshot *coreGLXRuntimeSnapshot) {
	reason := "GLX transport recovery exceeded deadline"
	if snapshot != nil && snapshot.PrimarySession != nil {
		reason = firstNonEmpty(snapshot.PrimarySession.LastError, snapshot.PrimarySession.LastRecoveryReason, reason)
		reason = fmt.Sprintf("%s (recoveryFailures=%d)", reason, snapshot.PrimarySession.RecoveryFailures)
	}
	hostWarnf("core GLX network recovery degraded: connectionGeneration=%d reason=%s", connectionGeneration, reason)
	s.setNetworkRecoveryState(connectionGeneration, "DEGRADED", "GLX_NETWORK_RECOVERY_FAILED", reason)
}

func (s *supervisor) handleCoreGLXRecoveryReady(ctx context.Context, connectionGeneration uint64, event coreGLXRecoveryEvent) {
	if event.Generation != 0 {
		s.mu.Lock()
		alreadyRefreshed := s.lastWhiteDNSRecoveryGeneration == event.Generation
		s.mu.Unlock()
		if alreadyRefreshed {
			hostInfof("core GLX network recovery ready duplicate skipped: networkGeneration=%d connectionGeneration=%d", event.Generation, connectionGeneration)
			s.setNetworkRecoveryState(connectionGeneration, "CONNECTED", "", "")
			return
		}
	}
	if !s.usesLegacyWhiteDomainIPPool() {
		reason := firstNonEmpty(event.Reason, "GLX transport rebound")
		hostInfof("core GLX network recovery ready: networkGeneration=%d connectionGeneration=%d reason=%s whiteDnsOwner=core-ttl-resolver", event.Generation, connectionGeneration, reason)
		s.markWhiteDNSRecoveryGeneration(event.Generation)
		s.setNetworkRecoveryState(connectionGeneration, "CONNECTED", "", "")
		return
	}
	if !s.setNetworkRecoveryState(connectionGeneration, "WHITE_DNS_REFRESHING", "", "") {
		return
	}
	reason := firstNonEmpty(event.Reason, "GLX transport rebound")
	hostInfof("core GLX network recovery ready: networkGeneration=%d connectionGeneration=%d reason=%s", event.Generation, connectionGeneration, reason)

	s.mu.Lock()
	coordinator := s.whiteDomainRefreshCoordinator
	s.mu.Unlock()
	if coordinator == nil {
		s.markWhiteDNSRecoveryGeneration(event.Generation)
		s.setNetworkRecoveryState(connectionGeneration, "CONNECTED", "", "")
		return
	}

	refreshCtx, cancel := context.WithTimeout(ctx, whiteDNSRecoveryTimeout)
	state, refreshed, refreshErr := coordinator.forceRefresh(refreshCtx, "glx-network-recovery")
	cancel()
	if !s.isConnectionGenerationCurrent(connectionGeneration) {
		return
	}
	if !refreshed {
		s.markWhiteDNSRecoveryGeneration(event.Generation)
		s.setNetworkRecoveryState(connectionGeneration, "CONNECTED", "", "")
		return
	}
	if refreshErr != nil {
		s.setNetworkRecoveryState(connectionGeneration, "DEGRADED", "WHITE_DNS_ROUTE_APPLY_FAILED", refreshErr.Error())
		return
	}
	required, ready, readinessReason := s.accWhiteDomainIPPoolReadiness()
	if whiteDomainPoolBlocksGlobalConnect(s.cfg.glxDataPayloadMode, required, ready) {
		readinessReason = firstNonEmpty(readinessReason, state.DegradedReason, "protected whiteDns refresh failed after network recovery")
		s.setNetworkRecoveryState(connectionGeneration, "DEGRADED", "WHITE_DNS_NOT_READY", readinessReason)
		return
	}
	if required && !ready {
		hostWarnf("flow_over_l3 whiteDns remains per-group degraded after network recovery: connectionGeneration=%d reason=%s", connectionGeneration, firstNonEmpty(readinessReason, state.DegradedReason, "pending"))
	}
	s.markWhiteDNSRecoveryGeneration(event.Generation)
	s.setNetworkRecoveryState(connectionGeneration, "CONNECTED", "", "")
}

func (s *supervisor) markWhiteDNSRecoveryGeneration(generation uint64) {
	if generation == 0 {
		return
	}
	s.mu.Lock()
	if generation > s.lastWhiteDNSRecoveryGeneration {
		s.lastWhiteDNSRecoveryGeneration = generation
	}
	s.mu.Unlock()
}

func (s *supervisor) setNetworkRecoveryState(connectionGeneration uint64, state, code, message string) bool {
	s.mu.Lock()
	if s.shuttingDown || s.connectionGeneration != connectionGeneration || !isCoreGLXRecoveryManagedState(s.connState, s.connErrorCode) {
		s.mu.Unlock()
		return false
	}
	s.connState = state
	s.connErrorCode = code
	s.connError = message
	s.connUpdatedAt = time.Now()
	status := s.connectStatusLocked()
	manifest := s.snapshotLocked()
	s.notifyConnectStatusWaitersLocked()
	s.mu.Unlock()
	_ = s.writeManifest(manifest)
	s.writeConnectStatusSnapshot(status)
	s.logConnectStatus(status)
	s.syncMessagePumpWithSessionAndConn()
	return true
}
