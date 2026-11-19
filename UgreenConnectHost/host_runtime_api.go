package main

import (
	"fmt"
	"strings"
	"time"
)

const runtimeConnectControlPlaneReadyTimeout = 30 * time.Second

func (s *supervisor) runtimeConnectAsync() connectResponse {
	s.mu.Lock()
	if s.connectInProgress || s.localNELInProgress {
		st := s.connectStatusLocked()
		s.mu.Unlock()
		return connectResponse{Status: "error", Message: "already connecting", Data: &st}
	}
	s.advanceConnectionGenerationLocked()
	s.connectInProgress = true
	st := s.connectStatusLocked()
	s.mu.Unlock()
	s.writeConnectStatusSnapshot(st)

	go func() {
		defer func() {
			s.setConnectInProgress(false)
		}()
		hostInfof("runtime connectOrchestrate async started")
		if err := s.connectOrchestrate(); err != nil {
			hostErrorf("runtime connectOrchestrate failed: %v", err)
		} else {
			hostInfof("runtime connectOrchestrate succeeded")
		}
	}()

	status := s.getConnectStatus()
	return connectResponse{Status: "ok", Message: "connect initiated", Data: &status}
}

func (s *supervisor) runtimeConnectControlPlane() connectResponse {
	s.mu.Lock()
	if s.connectInProgress || s.localNELInProgress {
		st := s.connectStatusLocked()
		s.mu.Unlock()
		return connectResponse{Status: "error", Message: "already connecting", Data: &st}
	}
	s.advanceConnectionGenerationLocked()
	s.connectInProgress = true
	st := s.connectStatusLocked()
	s.mu.Unlock()
	s.writeConnectStatusSnapshot(st)

	defer s.setConnectInProgress(false)
	hostInfof("runtime connectOrchestrate sync started")
	if err := s.connectOrchestrate(); err != nil {
		hostErrorf("runtime connectOrchestrate sync failed: %v", err)
		status := s.getConnectStatus()
		return connectResponse{Status: "error", Message: err.Error(), Data: &status}
	}
	hostInfof("runtime connectOrchestrate sync succeeded")
	status, ok, message := s.waitForRuntimeControlPlaneReady(runtimeConnectControlPlaneReadyTimeout)
	if !ok {
		hostWarnf("runtime connect control-plane not ready: %s", message)
		return connectResponse{Status: "error", Message: message, Data: &status}
	}
	return connectResponse{Status: "ok", Message: message, Data: &status}
}

func (s *supervisor) runtimeDisconnect() connectResponse {
	if err := s.disconnectOrchestrate(); err != nil {
		st := s.getConnectStatus()
		return connectResponse{Status: "error", Message: err.Error(), Data: &st}
	}
	st := s.getConnectStatus()
	return connectResponse{Status: "ok", Data: &st}
}

func (s *supervisor) runtimeConnectStatus() connectResponse {
	st := s.getConnectStatus()
	return connectResponse{Status: "ok", Data: &st}
}

func (s *supervisor) runtimeAttachTunFD(fd int) map[string]any {
	if fd < 0 {
		return map[string]any{"code": -1, "message": "invalid tun fd"}
	}
	s.setAndroidTunFD(fd)
	if err := s.applyAndroidTunToCore(); err != nil {
		if androidCoreTunBridgeAttached(s.cfg.runtimeDir) {
			s.setConnectState("CONNECTED", "", "")
			return map[string]any{
				"code":    0,
				"message": "ok",
				"data":    map[string]any{"mode": "core-bridge"},
			}
		}
		return map[string]any{"code": -1, "message": err.Error()}
	}
	return map[string]any{
		"code":    0,
		"message": "ok",
		"data": map[string]any{
			"tunFd":       s.getAndroidTunFD(),
			"inheritedFd": androidInheritedTunFD,
		},
	}
}

func (s *supervisor) runtimeDetachTun() map[string]any {
	if err := s.detachAndroidTunFromCore(); err != nil {
		return map[string]any{"code": -1, "message": err.Error()}
	}
	return map[string]any{"code": 0, "message": "ok"}
}

func (s *supervisor) runtimeTunStatus() map[string]any {
	return map[string]any{
		"code": 0,
		"data": map[string]any{
			"hostTunFd":   s.getAndroidTunFD(),
			"inheritedFd": androidInheritedTunFD,
			"socketPath":  androidTunFdSocketPath(s.cfg.runtimeDir),
		},
	}
}

func responseOK(resp connectResponse) bool {
	return strings.EqualFold(strings.TrimSpace(resp.Status), "ok")
}

func (s *supervisor) waitForRuntimeControlPlaneReady(timeout time.Duration) (connectStatusData, bool, string) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()

	for {
		status, ch := s.connectStatusAndWaitChannel()
		if runtimeControlPlaneReady(status) {
			return status, true, "connect completed"
		}
		if runtimeControlPlaneFailed(status) {
			return status, false, runtimeControlPlaneFailureMessage(status)
		}

		select {
		case <-ch:
		case <-deadline.C:
			status = s.getConnectStatus()
			return status, false, fmt.Sprintf(
				"runtime control-plane wait timeout after %s: state=%s code=%s reason=%s",
				timeout.String(),
				strings.TrimSpace(status.State),
				strings.TrimSpace(status.ErrorCode),
				firstNonEmpty(status.AndroidTunAttachBlockReason, status.ErrorMessage),
			)
		}
	}
}

func runtimeControlPlaneReady(status connectStatusData) bool {
	return strings.EqualFold(strings.TrimSpace(status.State), "CONNECTED") || status.AndroidTunAttachReady
}

func runtimeControlPlaneFailed(status connectStatusData) bool {
	state := strings.ToUpper(strings.TrimSpace(status.State))
	switch state {
	case "DEGRADED", "NC_LINK_FAILED", "DISCONNECTED":
		return true
	default:
		return false
	}
}

func runtimeControlPlaneFailureMessage(status connectStatusData) string {
	return firstNonEmpty(
		status.ErrorMessage,
		status.AndroidTunAttachBlockReason,
		status.ErrorCode,
		fmt.Sprintf("runtime control-plane failed: state=%s", strings.TrimSpace(status.State)),
	)
}
