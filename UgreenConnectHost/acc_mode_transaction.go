package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

type routeResolverACCTransition struct {
	ActiveACC         edgeAccConfigUpdate
	ActiveVNet        edgeVNetIPUpdate
	ActiveGeneration  uint64
	PendingACC        edgeAccConfigUpdate
	PendingGeneration uint64
}

type edgeAccUpdateTransaction struct {
	resolver   *routeResolver
	transition *routeResolverACCTransition

	mu        sync.Mutex
	persisted bool
	done      bool
}

type accModeSwitchSnapshot struct {
	lastAccPayload           map[string]any
	lastAccPayloadAt         time.Time
	lastAccPayloadType       string
	connState                string
	connErrorCode            string
	connError                string
	lastAppliedDataPlaneKey  string
	lastDataPlaneApplyAt     time.Time
	lastDataPlaneApplySource string
}

type blackWhiteMessageStateSnapshot struct {
	payload     map[string]any
	payloadAt   time.Time
	rules       runtimePolicyRules
	dnsOverride runtimeDNSOverride
}

func shouldUseAtomicACCUpdate(state, lastAppliedKey string, current, next edgeAccConfigUpdate) bool {
	if strings.TrimSpace(state) != "CONNECTED" || strings.TrimSpace(lastAppliedKey) == "" {
		return false
	}
	currentRaw, currentErr := json.Marshal(canonicalMode0ACCDataPlaneConfig(current))
	nextRaw, nextErr := json.Marshal(canonicalMode0ACCDataPlaneConfig(next))
	return currentErr == nil && nextErr == nil && !bytes.Equal(currentRaw, nextRaw)
}

func (s *supervisor) beginACCModeSwitchBarrier() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.modeSwitchInProgress || s.dataPlaneApplyRunning || s.connectInProgress {
		return false
	}
	s.modeSwitchInProgress = true
	if s.scheduledDataPlaneTimer != nil {
		s.scheduledDataPlaneTimer.Stop()
		s.scheduledDataPlaneTimer = nil
		s.scheduledDataPlaneGeneration = 0
		s.scheduledDataPlaneAt = time.Time{}
		if source := strings.TrimSpace(s.scheduledDataPlaneSource); source != "" {
			s.dataPlaneApplyPending = true
			s.dataPlaneApplyPendingSource = preferDataPlaneApplySource(s.dataPlaneApplyPendingSource, source)
		}
		s.scheduledDataPlaneSource = ""
	}
	return true
}

func (s *supervisor) endACCModeSwitchBarrier() {
	s.mu.Lock()
	s.modeSwitchInProgress = false
	pending := s.dataPlaneApplyPending && !s.dataPlaneApplyRunning
	source := strings.TrimSpace(s.dataPlaneApplyPendingSource)
	if pending {
		s.dataPlaneApplyPending = false
		s.dataPlaneApplyPendingSource = ""
	}
	s.mu.Unlock()
	if pending {
		s.scheduleDataPlaneApply(firstNonEmpty(source, "mode-switch-follow-up"), 300*time.Millisecond)
	}
}

func (s *supervisor) snapshotBlackWhiteMessageState() blackWhiteMessageStateSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return blackWhiteMessageStateSnapshot{
		payload:     cloneMapAny(s.lastBlackWhitePayload),
		payloadAt:   s.lastBlackWhitePayloadAt,
		rules:       s.lastBlackWhiteRules,
		dnsOverride: s.runtimeDNSOverride,
	}
}

func (s *supervisor) restoreBlackWhiteMessageState(snapshot blackWhiteMessageStateSnapshot) {
	s.mu.Lock()
	s.lastBlackWhitePayload = cloneMapAny(snapshot.payload)
	s.lastBlackWhitePayloadAt = snapshot.payloadAt
	s.lastBlackWhiteRules = snapshot.rules
	s.runtimeDNSOverride = snapshot.dnsOverride
	s.mu.Unlock()
}

func (r *routeResolver) beginEdgeAccUpdateTransaction(req edgeAccConfigUpdate) (*edgeAccUpdateTransaction, int, error) {
	if r == nil {
		return nil, 0, fmt.Errorf("route resolver unavailable")
	}
	r.accUpdateMu.Lock()
	prepared, err := prepareEdgeAccUpdate(req)
	if err != nil {
		r.accUpdateMu.Unlock()
		return nil, 0, err
	}

	r.accMu.RLock()
	activeACC := cloneEdgeAccConfigUpdate(r.accConfig)
	r.accMu.RUnlock()
	r.vnetMu.RLock()
	activeVNet := cloneEdgeVNetIPUpdate(r.vnetConfig)
	r.vnetMu.RUnlock()
	_, pendingGeneration, err := buildACCExitTargets(prepared, activeVNet)
	if err != nil {
		r.accUpdateMu.Unlock()
		return nil, 0, fmt.Errorf("prepare pending exit targets: %w", err)
	}
	_, activeGeneration, _ := buildACCExitTargets(activeACC, activeVNet)
	transition := &routeResolverACCTransition{
		ActiveACC:         activeACC,
		ActiveVNet:        activeVNet,
		ActiveGeneration:  activeGeneration,
		PendingACC:        cloneEdgeAccConfigUpdate(prepared),
		PendingGeneration: pendingGeneration,
	}
	r.accTransitionMu.Lock()
	r.accTransition = transition
	r.accTransitionMu.Unlock()
	r.installEdgeAccUpdate(prepared)
	return &edgeAccUpdateTransaction{resolver: r, transition: transition}, len(prepared.Groups), nil
}

func (t *edgeAccUpdateTransaction) ActiveGeneration() uint64 {
	if t == nil || t.transition == nil {
		return 0
	}
	return t.transition.ActiveGeneration
}

func (t *edgeAccUpdateTransaction) PendingGeneration() uint64 {
	if t == nil || t.transition == nil {
		return 0
	}
	return t.transition.PendingGeneration
}

func (t *edgeAccUpdateTransaction) PersistPending() error {
	if t == nil || t.resolver == nil || t.transition == nil {
		return fmt.Errorf("ACC transaction unavailable")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return fmt.Errorf("ACC transaction already completed")
	}
	if t.persisted {
		return nil
	}
	if err := t.resolver.writePendingEdgeAccToDisk(t.transition.PendingACC, t.transition.PendingGeneration); err != nil {
		return err
	}
	t.persisted = true
	return nil
}

func (t *edgeAccUpdateTransaction) Commit() error {
	if t == nil || t.resolver == nil || t.transition == nil {
		return fmt.Errorf("ACC transaction unavailable")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return nil
	}
	if !t.persisted {
		if err := t.resolver.writePendingEdgeAccToDisk(t.transition.PendingACC, t.transition.PendingGeneration); err != nil {
			return err
		}
		t.persisted = true
	}
	if err := t.resolver.commitPendingEdgeAccToDisk(t.transition.PendingACC, t.transition.PendingGeneration); err != nil {
		return err
	}
	t.resolver.clearACCTransition(t.transition)
	t.done = true
	t.resolver.accUpdateMu.Unlock()
	return nil
}

func (t *edgeAccUpdateTransaction) Rollback() error {
	if t == nil || t.resolver == nil || t.transition == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return nil
	}
	t.resolver.installEdgeAccUpdate(t.transition.ActiveACC)
	var persistErr error
	if t.persisted {
		persistErr = t.resolver.clearPendingEdgeAccFromDisk()
	}
	t.resolver.clearACCTransition(t.transition)
	t.done = true
	t.resolver.accUpdateMu.Unlock()
	return persistErr
}

func (r *routeResolver) clearACCTransition(expected *routeResolverACCTransition) {
	r.accTransitionMu.Lock()
	if r.accTransition == expected {
		r.accTransition = nil
	}
	r.accTransitionMu.Unlock()
}

func (r *routeResolver) exitTargetsForGeneration(requested uint64) ([]accExitTarget, uint64, error) {
	if r == nil {
		return nil, 0, fmt.Errorf("%w: route resolver unavailable", errExitRouteUnavailable)
	}
	r.accMu.RLock()
	currentACC := cloneEdgeAccConfigUpdate(r.accConfig)
	r.accMu.RUnlock()
	r.vnetMu.RLock()
	currentVNet := cloneEdgeVNetIPUpdate(r.vnetConfig)
	r.vnetMu.RUnlock()
	currentTargets, currentGeneration, currentErr := buildACCExitTargets(currentACC, currentVNet)
	if requested != 0 && currentErr == nil && requested == currentGeneration {
		return currentTargets, currentGeneration, nil
	}

	r.accTransitionMu.RLock()
	transition := r.accTransition
	var activeACC edgeAccConfigUpdate
	var activeVNet edgeVNetIPUpdate
	if transition != nil {
		activeACC = cloneEdgeAccConfigUpdate(transition.ActiveACC)
		activeVNet = cloneEdgeVNetIPUpdate(transition.ActiveVNet)
	}
	r.accTransitionMu.RUnlock()
	activeGeneration := uint64(0)
	if transition != nil {
		activeTargets, generation, activeErr := buildACCExitTargets(activeACC, activeVNet)
		activeGeneration = generation
		if requested != 0 && activeErr == nil && requested == generation {
			return activeTargets, generation, nil
		}
	}
	if requested == 0 || currentErr == nil {
		return nil, 0, fmt.Errorf("%w: requested=%d pending=%d active=%d", errStaleExitGeneration, requested, currentGeneration, activeGeneration)
	}
	return nil, 0, fmt.Errorf("%w: %v", errExitRouteUnavailable, currentErr)
}

func cloneEdgeAccConfigUpdate(in edgeAccConfigUpdate) edgeAccConfigUpdate {
	out := in
	out.Groups = make([]edgeAccGroup, len(in.Groups))
	for i := range in.Groups {
		out.Groups[i] = cloneEdgeAccGroup(in.Groups[i])
	}
	if in.Catalog != nil {
		catalog := *in.Catalog
		out.Catalog = &catalog
	}
	if in.SelectionNormalization != nil {
		normalization := *in.SelectionNormalization
		out.SelectionNormalization = &normalization
	}
	if in.VnetIP != nil {
		vnet := cloneEdgeVNetIPUpdate(*in.VnetIP)
		out.VnetIP = &vnet
	}
	return out
}

func cloneEdgeVNetIPUpdate(in edgeVNetIPUpdate) edgeVNetIPUpdate {
	out := in
	out.ExportEdge = make([]edgeVNetIPExport, len(in.ExportEdge))
	for i := range in.ExportEdge {
		out.ExportEdge[i] = in.ExportEdge[i]
		out.ExportEdge[i].ExportIP = append([]string(nil), in.ExportEdge[i].ExportIP...)
	}
	return out
}

func (s *supervisor) snapshotACCModeSwitchState() accModeSwitchSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return accModeSwitchSnapshot{
		lastAccPayload:           cloneMapAny(s.lastAccPayload),
		lastAccPayloadAt:         s.lastAccPayloadAt,
		lastAccPayloadType:       s.lastAccPayloadType,
		connState:                s.connState,
		connErrorCode:            s.connErrorCode,
		connError:                s.connError,
		lastAppliedDataPlaneKey:  s.lastAppliedDataPlaneKey,
		lastDataPlaneApplyAt:     s.lastDataPlaneApplyAt,
		lastDataPlaneApplySource: s.lastDataPlaneApplySource,
	}
}

func (s *supervisor) restoreACCModeSwitchState(snapshot accModeSwitchSnapshot) {
	s.mu.Lock()
	s.lastAccPayload = cloneMapAny(snapshot.lastAccPayload)
	s.lastAccPayloadAt = snapshot.lastAccPayloadAt
	s.lastAccPayloadType = snapshot.lastAccPayloadType
	s.lastAppliedDataPlaneKey = snapshot.lastAppliedDataPlaneKey
	s.lastDataPlaneApplyAt = snapshot.lastDataPlaneApplyAt
	s.lastDataPlaneApplySource = snapshot.lastDataPlaneApplySource
	s.mu.Unlock()
	s.refreshConnectionSnapshot()
	s.setConnectState(snapshot.connState, snapshot.connErrorCode, snapshot.connError)
}

func (s *supervisor) rollbackACCModeSwitch(transaction *edgeAccUpdateTransaction, snapshot accModeSwitchSnapshot, previousCore []byte) error {
	var errors []string
	if len(previousCore) > 0 {
		current, readErr := os.ReadFile(s.cfg.configPath)
		if readErr != nil || !bytes.Equal(current, previousCore) {
			if err := s.applyCoreConfigWithRollback(previousCore); err != nil {
				errors = append(errors, "restore Core: "+err.Error())
			}
		}
	}
	if err := transaction.Rollback(); err != nil {
		errors = append(errors, "restore ACC: "+err.Error())
	}
	s.restoreACCModeSwitchState(snapshot)
	if len(errors) > 0 {
		return fmt.Errorf("%s", strings.Join(errors, "; "))
	}
	return nil
}

func (s *supervisor) writeACCModeSwitchStatus(result, stage string, active, pending edgeAccConfigUpdate, activeGeneration, pendingGeneration uint64, err error) {
	payload := map[string]any{
		"updatedAt":         time.Now().UTC().Format(time.RFC3339Nano),
		"result":            strings.TrimSpace(result),
		"stage":             strings.TrimSpace(stage),
		"activeMode":        normalizeAccMode(active.Mode),
		"activeDirection":   normalizeAccDirection(active.Direction),
		"activeGeneration":  activeGeneration,
		"pendingMode":       normalizeAccMode(pending.Mode),
		"pendingDirection":  normalizeAccDirection(pending.Direction),
		"pendingGeneration": pendingGeneration,
	}
	if err != nil {
		payload["errorCode"] = "MODE_SWITCH_FAILED"
		payload["error"] = err.Error()
	}
	s.writeJSONSnapshot("mode-switch-status.json", payload)
}
