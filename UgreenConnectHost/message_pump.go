package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const deferredMessageQueueSize = 256

type deferredPulledMessage struct {
	uuid          string
	msgType       string
	data          map[string]any
	pulledAt      time.Time
	generation    uint64
	confirmResult chan bool
}

func (s *supervisor) startMessagePump() {
	s.mu.Lock()
	if s.msgPumpRunning {
		if s.msgDeferredGeneration == s.sessionGeneration {
			s.mu.Unlock()
			return
		}
		cancel := s.msgPumpCancel
		deferredCancel := s.msgDeferredCancel
		s.msgPumpCancel = nil
		s.msgDeferredCancel = nil
		s.msgDeferredQueue = nil
		s.msgDeferredGeneration = 0
		s.msgPumpRunning = false
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		if deferredCancel != nil {
			deferredCancel()
		}
		s.mu.Lock()
	}
	generation := s.sessionGeneration
	ctx, cancel := context.WithCancel(context.Background())
	deferredCtx, deferredCancel := context.WithCancel(context.Background())
	deferredQueue := make(chan deferredPulledMessage, deferredMessageQueueSize)
	s.msgPumpCancel = cancel
	s.msgDeferredCancel = deferredCancel
	s.msgDeferredQueue = deferredQueue
	s.msgDeferredGeneration = generation
	s.msgPumpRunning = true
	s.msgLastError = ""
	s.mu.Unlock()

	go s.deferredMessageWorker(deferredCtx, generation, deferredQueue)
	go s.messagePumpLoop(ctx, generation)
}

func (s *supervisor) stopMessagePump() {
	s.mu.Lock()
	cancel := s.msgPumpCancel
	deferredCancel := s.msgDeferredCancel
	s.msgPumpCancel = nil
	s.msgDeferredCancel = nil
	s.msgDeferredQueue = nil
	s.msgDeferredGeneration = 0
	s.msgPumpRunning = false
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if deferredCancel != nil {
		deferredCancel()
	}
}

func (s *supervisor) messagePumpLoop(ctx context.Context, generation uint64) {
	backoff := time.Second
	for {
		if !s.isSessionGenerationCurrent(generation) {
			hostInfof("message pull stopped: stale session generation=%d", generation)
			return
		}
		select {
		case <-ctx.Done():
			return
		default:
		}

		serialReady := strings.TrimSpace(s.cfg.ctrlSerial) != ""
		if !serialReady {
			s.mu.Lock()
			s.msgLastError = "message pull waiting: ctrl serial not ready"
			s.mu.Unlock()
			time.Sleep(5 * time.Second)
			continue
		}

		data, err := s.pullCtrlMessage(ctx)
		if err != nil {
			if ctx.Err() != nil || !s.isSessionGenerationCurrent(generation) {
				hostInfof("message pull discard after session change: generation=%d", generation)
				return
			}
			s.mu.Lock()
			s.msgFailCount++
			s.msgLastError = err.Error()
			s.mu.Unlock()
			time.Sleep(backoff)
			if backoff < 30*time.Second {
				backoff *= 2
				if backoff > 30*time.Second {
					backoff = 30 * time.Second
				}
			}
			continue
		}

		backoff = time.Second
		s.mu.Lock()
		s.msgPullCount++
		s.msgLastPullAt = time.Now()
		s.msgLastError = ""
		s.mu.Unlock()
		if ctx.Err() != nil || !s.isSessionGenerationCurrent(generation) {
			hostInfof("message pull result discarded: stale session generation=%d", generation)
			return
		}

		uuid := extractMessageUUID(data)
		if strings.TrimSpace(uuid) == "" {
			continue
		}
		msgType := extractMessageType(data)
		code := "0"
		confirmMsg := "received"
		var deferredConfirmResult chan bool
		if msgType == "EDGE_VNET_IP" {
			ok, reason := s.handleEdgeVNetIPMessage(data)
			if ok {
				confirmMsg = reason
			} else {
				code = "1"
				confirmMsg = reason
			}
			hostInfof("message edge-vnet sync-applied: uuid=%s generation=%d ok=%t reason=%s", strings.TrimSpace(uuid), generation, ok, reason)
		} else if messageAppliesBeforeConfirm(msgType) {
			ok, reason := s.handlePulledMessage(data)
			if ok {
				if strings.TrimSpace(reason) != "" {
					confirmMsg = reason
				}
			} else {
				code = "1"
				confirmMsg = reason
			}
			hostInfof("message local-first applied: type=%s uuid=%s generation=%d ok=%t reason=%s", msgType, strings.TrimSpace(uuid), generation, ok, strings.TrimSpace(reason))
		} else {
			confirmResult := make(chan bool, 1)
			deferredConfirmResult = confirmResult
			if err := s.enqueueDeferredPulledMessage(deferredPulledMessage{
				uuid:          uuid,
				msgType:       msgType,
				data:          data,
				pulledAt:      time.Now(),
				generation:    generation,
				confirmResult: confirmResult,
			}); err != nil {
				hostWarnf("message deferred queue full: type=%s uuid=%s generation=%d err=%v", msgType, strings.TrimSpace(uuid), generation, err)
				s.mu.Lock()
				s.msgFailCount++
				s.msgLastError = err.Error()
				s.mu.Unlock()
				time.Sleep(backoff)
				if backoff < 30*time.Second {
					backoff *= 2
					if backoff > 30*time.Second {
						backoff = 30 * time.Second
					}
				}
				continue
			}
			hostInfof("message fast-confirm queued: type=%s uuid=%s generation=%d", msgType, strings.TrimSpace(uuid), generation)
		}
		_, err = s.confirmCtrlMessage(ctx, uuid, code, confirmMsg)
		if err != nil {
			if deferredConfirmResult != nil {
				s.signalDeferredConfirmResult(deferredConfirmResult, false)
			}
			if ctx.Err() != nil || !s.isSessionGenerationCurrent(generation) {
				hostInfof("message confirm discarded after session change: generation=%d uuid=%s", generation, strings.TrimSpace(uuid))
				return
			}
			s.mu.Lock()
			s.msgFailCount++
			s.msgLastError = err.Error()
			s.mu.Unlock()
			continue
		}
		if deferredConfirmResult != nil {
			s.signalDeferredConfirmResult(deferredConfirmResult, true)
		}
		s.mu.Lock()
		s.msgConfirmCount++
		s.msgLastConfirmAt = time.Now()
		s.msgLastError = ""
		s.mu.Unlock()
	}
}

func (s *supervisor) signalDeferredConfirmResult(ch chan bool, confirmed bool) {
	if ch == nil {
		return
	}
	select {
	case ch <- confirmed:
	default:
	}
}

func messageAppliesBeforeConfirm(msgType string) bool {
	switch strings.ToUpper(strings.TrimSpace(msgType)) {
	case "BLACK_WHITE", "HOSTNAME", "IP_GROUP", "PORT_GROUP":
		return true
	default:
		return false
	}
}

func extractMessageType(data map[string]any) string {
	if data == nil {
		return ""
	}
	return strings.ToUpper(strings.TrimSpace(stringOfAny(data["type"])))
}

func (s *supervisor) enqueueDeferredPulledMessage(msg deferredPulledMessage) error {
	if s == nil {
		return fmt.Errorf("supervisor missing")
	}
	s.mu.Lock()
	queue := s.msgDeferredQueue
	generation := s.msgDeferredGeneration
	s.mu.Unlock()
	if queue == nil || generation != msg.generation {
		return fmt.Errorf("deferred queue unavailable for generation=%d", msg.generation)
	}
	if msg.confirmResult == nil {
		return fmt.Errorf("deferred confirm signal missing")
	}
	select {
	case queue <- msg:
		hostDebugf("message deferred enqueue: type=%s uuid=%s generation=%d", msg.msgType, strings.TrimSpace(msg.uuid), msg.generation)
		return nil
	default:
		return fmt.Errorf("deferred message queue full")
	}
}

func (s *supervisor) deferredMessageWorker(ctx context.Context, generation uint64, queue <-chan deferredPulledMessage) {
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-queue:
			if !ok {
				return
			}
			if msg.generation != generation || !s.isSessionGenerationCurrent(msg.generation) {
				hostInfof(
					"message deferred stale drop: type=%s uuid=%s oldGen=%d workerGen=%d",
					msg.msgType,
					strings.TrimSpace(msg.uuid),
					msg.generation,
					generation,
				)
				continue
			}
			select {
			case <-ctx.Done():
				return
			case confirmed := <-msg.confirmResult:
				if !confirmed {
					hostInfof("message deferred drop after confirm failure: type=%s uuid=%s generation=%d", msg.msgType, strings.TrimSpace(msg.uuid), msg.generation)
					continue
				}
			}
			startedAt := time.Now()
			hostInfof("message deferred apply start: type=%s uuid=%s generation=%d", msg.msgType, strings.TrimSpace(msg.uuid), msg.generation)
			ok, applyMsg := s.handlePulledMessage(msg.data)
			if !ok {
				hostWarnf("message deferred apply failed: type=%s uuid=%s generation=%d costMs=%d err=%s", msg.msgType, strings.TrimSpace(msg.uuid), msg.generation, time.Since(startedAt).Milliseconds(), strings.TrimSpace(applyMsg))
				s.mu.Lock()
				s.msgFailCount++
				s.msgLastError = applyMsg
				s.mu.Unlock()
				continue
			}
			hostInfof("message deferred apply done: type=%s uuid=%s generation=%d costMs=%d", msg.msgType, strings.TrimSpace(msg.uuid), msg.generation, time.Since(startedAt).Milliseconds())
		}
	}
}

func (s *supervisor) handlePulledMessage(data map[string]any) (bool, string) {
	if data == nil {
		return true, ""
	}
	msgType := extractMessageType(data)
	hostInfof("message pull: received msgType=%s keys=%v", msgType, mapKeysOf(data))

	if msgType == "HOSTNAME" {
		return s.handlePolicyPackageMessage(data, msgType)
	}
	if msgType == "BLACK_WHITE" {
		return s.handlePolicyPackageMessage(data, msgType)
	}
	if msgType == "IP_GROUP" {
		return s.handlePolicyPackageMessage(data, msgType)
	}
	if msgType == "PORT_GROUP" {
		return s.handlePolicyPackageMessage(data, msgType)
	}
	if msgType == "EDGE_VNET_IP" {
		return s.handleEdgeVNetIPMessage(data)
	}
	if msgType == "LICENSE_ACCELERATION" {
		return s.handleLicenseAccelerationMessage(data)
	}

	cfg, typ, reason := extractPushConfigAdvanced(data, msgType)
	if cfg == nil {
		if pkgCfg, pkgType, err := s.fetchPushConfigFromPackage(data); err == nil && pkgCfg != nil {
			cfg, typ = pkgCfg, pkgType
			reason = ""
		}
	}
	s.appendMessageHistory(data, msgType, typ, cfg != nil, reason)
	if cfg == nil {
		s.mu.Lock()
		s.lastRejectReason = reason
		s.mu.Unlock()
		// Non-connect payloads are ignored unless they can be recognized as ACC JSON.
		return true, ""
	}
	if hasSaseLinks(cfg) {
		s.setLastLinksPayload(cfg, typ)
	}
	if saved, reason := s.trySaveAccJSONFromMessage(cfg, data); saved {
		if !isSuccessfulAccMessagePullReason(reason) {
			return false, reason
		}
		return true, ""
	}
	s.setLastPushConfig(cfg, typ)
	return true, ""
}

func isSuccessfulAccMessagePullReason(reason string) bool {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return true
	}
	return strings.HasPrefix(reason, "acc-json-saved")
}

func stringOfAny(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

func (s *supervisor) writeACCJSONSnapshot(base string, data map[string]any, payload any) {
	s.writeJSONSnapshot(base, payload)
	qualified := qualifyACCSnapshotName(base, data)
	if qualified == "" || strings.EqualFold(qualified, base) {
		return
	}
	s.writeJSONSnapshot(qualified, payload)
}

func qualifyACCSnapshotName(base string, data map[string]any) string {
	base = strings.TrimSpace(base)
	if base == "" {
		return ""
	}
	token := accSnapshotToken(data)
	if token == "" {
		return base
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if ext == "" {
		ext = ".json"
	}
	return stem + "." + token + ext
}

func accSnapshotToken(data map[string]any) string {
	if data == nil {
		return ""
	}
	parts := make([]string, 0, 2)
	if msgType := sanitizeSnapshotToken(stringOfAny(data["type"])); msgType != "" {
		parts = append(parts, msgType)
	}
	if uuid := sanitizeSnapshotToken(extractMessageUUID(data)); uuid != "" {
		parts = append(parts, uuid)
	}
	return strings.Join(parts, ".")
}

func sanitizeSnapshotToken(in string) string {
	in = strings.TrimSpace(strings.ToLower(in))
	if in == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(in))
	lastUnderscore := false
	for _, r := range in {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastUnderscore = false
		case !lastUnderscore:
			b.WriteByte('_')
			lastUnderscore = true
		}
	}
	return strings.Trim(b.String(), "_")
}

func isAccRelatedMessageType(msgType string) bool {
	switch strings.ToUpper(strings.TrimSpace(msgType)) {
	case "EDGE_NODE_ACCELERATION", "LICENSE_ACCELERATION", "EDGE_NODE_EXPORT":
		return true
	default:
		return false
	}
}

func packagePathOfMessage(msg map[string]any) string {
	if msg == nil {
		return ""
	}
	pkgObj, ok := msg["pkg"].(map[string]any)
	if !ok {
		return ""
	}
	path, _ := pkgObj["path"].(string)
	return strings.TrimSpace(path)
}

func countGroups(cfg map[string]any) int {
	if cfg == nil {
		return 0
	}
	if groups, ok := cfg["groups"].([]any); ok {
		return len(groups)
	}
	if data, ok := cfg["data"].(map[string]any); ok {
		if groups, ok := data["groups"].([]any); ok {
			return len(groups)
		}
	}
	return 0
}

func firstAccExportSN(cfg map[string]any) string {
	req, _, found := extractAccConfigAdvanced(cfg)
	if !found {
		return ""
	}
	if sn, _, ok := primaryExportSNFromACC(req); ok {
		return sn
	}
	return ""
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (s *supervisor) handlePolicyPackageMessage(data map[string]any, msgType string) (bool, string) {
	payload, source, _, err := s.fetchPolicyPayloadFromMessage(data, msgType)
	if err != nil {
		hostWarnf("message pull policy fetch failed: msgType=%s err=%v", msgType, err)
		return false, err.Error()
	}
	var (
		preparation          blackWhitePolicyPreparationStatus
		ignoreBusinessPolicy bool
	)
	if msgType == "BLACK_WHITE" {
		payload, preparation, ignoreBusinessPolicy, err = prepareBlackWhitePolicyForMode(payload, s.cfg.runtimeDir)
		if err != nil {
			hostWarnf("black-white policy selection normalization failed: source=%s err=%v", source, err)
			return false, err.Error()
		}
		hostInfof(
			"black-white policy selection prepared: source=%s contract=%s ignored=%t catalogExcluded=%d suppressedLegacyIpRules=%d",
			source,
			preparation.Source,
			ignoreBusinessPolicy,
			preparation.CatalogExcluded,
			preparation.SuppressedLegacyIPRules,
		)
	}

	var (
		rules          runtimePolicyRules
		policyChanged  bool
		dnsChanged     bool
		accApplyResult string
		policySnapshot blackWhiteMessageStateSnapshot
	)
	if msgType == "BLACK_WHITE" {
		policySnapshot = s.snapshotBlackWhiteMessageState()
	}
	if override, ok := extractRuntimeDNSOverride(payload); ok {
		override.Source = msgType + ":" + source
		dnsChanged = s.setRuntimeDNSOverride(override)
	}
	if !ignoreBusinessPolicy {
		rules = decodeRuntimePolicyRulesByMessageType(payload, msgType)
	}
	if msgType == "BLACK_WHITE" {
		rules.PolicySources = append(rules.PolicySources, preparation.policySources()...)
		rules = rules.normalized()
	}
	switch msgType {
	case "HOSTNAME":
		policyChanged = s.setHostnamePolicyPayload(payload, rules)
		hostInfof("hostname rules updated: changed=%t rules=%d dnsChanged=%t source=%s", policyChanged, policyRuleCount(rules), dnsChanged, source)
	case "BLACK_WHITE":
		// An embedded ACC update owns the complete mode-switch transaction. Do
		// not wake the old generation between staging policy and staging ACC.
		policyChanged = s.setBlackWhitePolicyPayloadWithWake(payload, rules, !hasAccGroups(payload))
		accApplyResult, err = s.tryApplyACCPayloadFromPolicyPackage(data, payload, source)
		if err != nil {
			s.restoreBlackWhiteMessageState(policySnapshot)
			hostWarnf("message pull policy apply failed: msgType=%s source=%s err=%v", msgType, source, err)
			return false, err.Error()
		}
		if hasAccGroups(payload) && policyChanged {
			s.notifyBlackWhitePolicyReady()
		}
		hostInfof("blackwhite rules updated: changed=%t rules=%d dnsChanged=%t source=%s", policyChanged, policyRuleCount(rules), dnsChanged, source)
	case "IP_GROUP":
		policyChanged = s.setIPGroupPolicyPayload(payload, rules)
		hostInfof("ip-group rules updated: changed=%t rules=%d dnsChanged=%t source=%s", policyChanged, policyRuleCount(rules), dnsChanged, source)
	case "PORT_GROUP":
		policyChanged = s.setPortGroupPolicyPayload(payload, rules)
		hostInfof("port-group rules updated: changed=%t rules=%d dnsChanged=%t source=%s", policyChanged, policyRuleCount(rules), dnsChanged, source)
	default:
		return true, ""
	}
	if rules.empty() && !dnsChanged {
		hostInfof("policy message outcome: msgType=%s result=empty source=%s", msgType, source)
		return true, ""
	}
	if !policyChanged && !dnsChanged {
		hostInfof("policy message outcome: msgType=%s result=unchanged source=%s acc=%t", msgType, source, strings.TrimSpace(accApplyResult) != "")
		return true, ""
	}
	if err := s.triggerPolicyRuleReRenderIfNeeded(strings.ToLower(msgType) + "-message-pull"); err != nil {
		if msgType == "BLACK_WHITE" {
			s.restoreBlackWhiteMessageState(policySnapshot)
		}
		hostWarnf("message pull policy apply failed: msgType=%s err=%v", msgType, err)
		return false, err.Error()
	}
	hostInfof("policy message outcome: msgType=%s result=updated source=%s acc=%t", msgType, source, strings.TrimSpace(accApplyResult) != "")
	return true, ""
}

func (s *supervisor) captureHostnamePayload(data map[string]any) {
	if s == nil {
		return
	}
	clone := cloneAnyMap(data)
	s.mu.Lock()
	s.lastHostnamePayload = clone
	s.mu.Unlock()
	hostInfof("hostname payload captured: keys=%v", mapKeysOf(clone))
}

func (s *supervisor) captureBlackWhitePayload(data map[string]any) {
	if s == nil {
		return
	}
	clone := cloneAnyMap(data)
	s.mu.Lock()
	s.lastBlackWhitePayload = clone
	s.mu.Unlock()
	hostInfof("blackwhite payload captured: keys=%v", mapKeysOf(clone))
}

func (s *supervisor) snapshotHostnamePayload(data map[string]any) string {
	s.writeJSONSnapshot("message-pull-hostname.json", data)
	return "hostname-captured"
}

func (s *supervisor) snapshotBlackWhitePayload(data map[string]any) string {
	s.writeJSONSnapshot("message-pull-blackwhite.json", data)
	return "blackwhite-captured"
}

func (s *supervisor) snapshotPolicyPackage(msgType string, snapshot policyPackageSnapshot) {
	name := "policy-package.snapshot.json"
	switch msgType {
	case "HOSTNAME":
		name = "hostname-policy-package.json"
	case "BLACK_WHITE":
		name = "blackwhite-policy-package.json"
	}
	s.writeJSONSnapshot(name, snapshot)
}

func (s *supervisor) tryApplyACCPayloadFromPolicyPackage(data map[string]any, payload map[string]any, source string) (string, error) {
	if payload == nil || !hasAccGroups(payload) {
		return "", nil
	}
	saved, reason := s.trySaveAccJSONFromMessage(payload, data)
	if !saved {
		return "", nil
	}
	if !isSuccessfulAccMessagePullReason(reason) {
		return "", fmt.Errorf("%s", strings.TrimSpace(reason))
	}
	hostInfof("policy package ACC applied: source=%s result=%s", source, reason)
	return reason, nil
}

func (s *supervisor) handleLicenseAccelerationMessage(data map[string]any) (bool, string) {
	if _, _, err := extractMessageBodyObject(data); err != nil {
		return true, ""
	}
	return true, ""
}

func (s *supervisor) handleEdgeVNetIPMessage(data map[string]any) (bool, string) {
	exports, err := s.applyEdgeVNetIPMessage(data, extractMessageUUID(data), 0)
	if err != nil {
		return false, err.Error()
	}
	return true, fmt.Sprintf("edge-vnet-ip-applied exports=%d", exports)
}

func (s *supervisor) applyEdgeVNetIPMessage(data map[string]any, uuid string, generation uint64) (int, error) {
	if s == nil || s.routeResolver == nil {
		return 0, errors.New("route resolver not initialized")
	}
	payload, source, err := extractMessageBodyObject(data)
	if err != nil {
		return 0, err
	}
	req, _, found := extractVNetIPUpdateAdvanced(payload)
	if !found {
		return 0, errors.New("invalid edge vnetip payload: no exportEdge")
	}
	count, err := s.routeResolver.applyEdgeVNetIPUpdate(req)
	if err != nil {
		hostWarnf("EDGE_VNET_IP sync apply failed: uuid=%s generation=%d source=%s exports=%d err=%v", strings.TrimSpace(uuid), generation, source, len(req.ExportEdge), err)
		return 0, err
	}
	hostInfof("EDGE_VNET_IP sync applied: uuid=%s generation=%d source=%s exports=%d ipMappings=%d", strings.TrimSpace(uuid), generation, source, len(req.ExportEdge), count)
	return len(req.ExportEdge), nil
}

func (s *supervisor) resolvePrimaryRouteAfterVNetIPMessage() error {
	if s == nil || s.routeResolver == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.routeResolverTimeout)
	defer cancel()
	target, state, err := s.routeResolver.TryResolvePrimaryACCRemoteRoute(ctx)
	if err != nil {
		return err
	}
	if state != routeReadyOK || target == nil {
		return fmt.Errorf("primary route not ready after EDGE_VNET_IP: state=%s", state)
	}
	hostInfof(
		"EDGE_VNET_IP resolved primary route: sn=%s nel=%s route40=%d source=%s",
		target.SN,
		target.NEL,
		target.Route40,
		target.Source,
	)
	return s.tryApplyDataPlaneAfterRuntimeUpdate("edge-vnet-ip-message-pull")
}

func extractMessageBodyObject(data map[string]any) (map[string]any, string, error) {
	if data == nil {
		return nil, "", fmt.Errorf("message body missing")
	}
	if content, ok := data["content"].(map[string]any); ok {
		if body, ok := content["body"]; ok {
			switch v := body.(type) {
			case map[string]any:
				return v, "content.body", nil
			case string:
				raw := strings.TrimSpace(v)
				if raw == "" {
					break
				}
				var obj map[string]any
				if err := json.Unmarshal([]byte(raw), &obj); err != nil {
					return nil, "", fmt.Errorf("decode content.body: %w", err)
				}
				return obj, "content.body", nil
			}
		}
	}
	if body, ok := data["body"].(map[string]any); ok {
		return body, "body", nil
	}
	if nested, ok := data["data"].(map[string]any); ok {
		return nested, "data", nil
	}
	if hasAccGroups(data) || hasVNetExportEdge(data) {
		return data, "direct", nil
	}
	return nil, "", fmt.Errorf("no json body found")
}

func (s *supervisor) snapshotIgnoredMessage(data map[string]any, msgType, reason string) string {
	if data == nil {
		return ""
	}
	return "ignored"
}

func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (s *supervisor) trySaveAccJSONFromMessage(cfg map[string]any, data map[string]any) (bool, string) {
	if s.routeResolver == nil {
		return false, ""
	}
	req, raw, found := extractAccConfigAdvanced(cfg)
	if !found {
		return false, ""
	}
	s.modeSwitchMu.Lock()
	defer s.modeSwitchMu.Unlock()

	s.routeResolver.accMu.RLock()
	currentACC := cloneEdgeAccConfigUpdate(s.routeResolver.accConfig)
	s.routeResolver.accMu.RUnlock()
	s.mu.Lock()
	currentState := s.connState
	lastAppliedKey := s.lastAppliedDataPlaneKey
	applyBusy := s.dataPlaneApplyRunning || s.connectInProgress
	s.mu.Unlock()
	cacheWithoutApply := shouldCacheMode0PolicyOnlyACCUpdate(currentState, lastAppliedKey, currentACC, req)
	atomicUpdate := shouldUseAtomicACCUpdate(currentState, lastAppliedKey, currentACC, req)
	if atomicUpdate {
		if applyBusy || !s.beginACCModeSwitchBarrier() {
			return true, "MODE_SWITCH_FAILED stage=stage reason=data-plane apply already running"
		}
		defer s.endACCModeSwitchBarrier()
	}

	var (
		transaction  *edgeAccUpdateTransaction
		modeSnapshot accModeSwitchSnapshot
		previousCore []byte
	)
	if atomicUpdate {
		var readErr error
		previousCore, readErr = os.ReadFile(s.cfg.configPath)
		if readErr != nil {
			return true, "MODE_SWITCH_FAILED stage=stage reason=read active Core config: " + readErr.Error()
		}
		modeSnapshot = s.snapshotACCModeSwitchState()
		var beginErr error
		transaction, _, beginErr = s.routeResolver.beginEdgeAccUpdateTransaction(req)
		if beginErr != nil {
			s.writeACCModeSwitchStatus("failed", "stage", currentACC, req, 0, 0, beginErr)
			return true, "MODE_SWITCH_FAILED stage=stage reason=" + beginErr.Error()
		}
		s.writeACCModeSwitchStatus("pending", "prewarm", currentACC, req, transaction.ActiveGeneration(), transaction.PendingGeneration(), nil)
	} else {
		if _, err := s.routeResolver.applyEdgeAccUpdate(req); err != nil {
			return true, err.Error()
		}
	}

	s.setLastAccPayload(cfg, "acc-message")
	failAtomicUpdate := func(stage string, applyErr error) (bool, string) {
		if transaction == nil {
			return true, applyErr.Error()
		}
		rollbackErr := s.rollbackACCModeSwitch(transaction, modeSnapshot, previousCore)
		if rollbackErr != nil {
			applyErr = fmt.Errorf("%w; rollback: %v", applyErr, rollbackErr)
		}
		s.writeACCModeSwitchStatus("failed", stage, currentACC, req, transaction.ActiveGeneration(), transaction.PendingGeneration(), applyErr)
		return true, fmt.Sprintf("MODE_SWITCH_FAILED stage=%s reason=%v", stage, applyErr)
	}

	groupCount, selectedSNCount, firstSN := summarizeEdgeAcc(req)
	if cacheWithoutApply {
		hostInfof(
			"ACC Mode 0 policy-only update cached without data-plane apply groups=%d selectedSNs=%d firstSN=%s persisted=%s",
			groupCount,
			selectedSNCount,
			firstSN,
			s.routeResolver.accConfigFilePath(),
		)
		return true, "acc-json-saved-mode-0-policy-only"
	}
	exitTargets, _, targetErr := s.routeResolver.currentExitTargetsForACC(req)
	if targetErr != nil {
		return failAtomicUpdate("resolve-exits", fmt.Errorf("resolve ACC exit targets: %w", targetErr))
	}
	snsByGroup := targetSNsByGroup(exitTargets)
	hostInfof(
		"ACC source=acc-message applied groups=%d selectedSNs=%d firstSN=%s persisted=%s",
		groupCount,
		selectedSNCount,
		firstSN,
		s.routeResolver.accConfigFilePath(),
	)
	// ACC data persisted from message-pull; wake any pending route finalize loop so it
	// can retry immediately rather than waiting for the next backoff tick.
	s.wakeRouteFinalize("acc-config-ready")

	// message-pull 路径不能只异步保存 ACC 配置，否则状态会长期停在 CONNECTED_CONTROL。
	// 这里改成同步执行后处理，确认出口 SN 的 NEL 都准备好后，直接推进数据面 apply。
	post := s.accMessagePullPostProcess(context.Background(), raw, snsByGroup)
	if post.err != nil {
		return failAtomicUpdate("prewarm", post.err)
	}
	if post.failed > 0 {
		return failAtomicUpdate("prewarm", fmt.Errorf("acc-json-postprocess partial: success=%d failed=%d", post.resolved, post.failed))
	}
	s.mu.Lock()
	curState := s.connState
	curCode := s.connErrorCode
	s.mu.Unlock()
	if curState == "CONNECTED_CONTROL" || curState == "ROUTE_TABLE_SYNCING" {
		s.setConnectState("ROUTE_TABLE_SYNCING", "ROUTE_TABLE_PENDING", "acc message pull ready; applying data plane")
	}
	if !isDataPlaneApplyCandidateState(strings.TrimSpace(curState), strings.TrimSpace(curCode)) {
		if transaction != nil {
			return failAtomicUpdate("apply-gate", fmt.Errorf("active data plane changed state=%s code=%s", strings.TrimSpace(curState), strings.TrimSpace(curCode)))
		}
		hostInfof("acc message pull keeps control-plane hot only: state=%s code=%s", strings.TrimSpace(curState), strings.TrimSpace(curCode))
		return true, "acc-json-saved-control-plane-only"
	}
	if transaction != nil {
		if err := transaction.PersistPending(); err != nil {
			return failAtomicUpdate("persist-pending", err)
		}
		s.writeACCModeSwitchStatus("pending", "core-apply", currentACC, req, transaction.ActiveGeneration(), transaction.PendingGeneration(), nil)
		if applyErr := s.tryApplyDataPlaneAfterRuntimeUpdate("acc-mode-switch"); applyErr != nil {
			return failAtomicUpdate("core-apply", applyErr)
		}
		if err := transaction.Commit(); err != nil {
			return failAtomicUpdate("commit", err)
		}
		s.writeACCModeSwitchStatus("committed", "ready", currentACC, req, transaction.ActiveGeneration(), transaction.PendingGeneration(), nil)
		return true, "acc-json-saved-and-applied"
	}
	if applyErr := s.tryApplyDataPlaneAfterACCPush(); applyErr != nil {
		s.handleBackgroundDataPlaneApplyError("acc-message-pull", applyErr)
		return true, applyErr.Error()
	}
	return true, "acc-json-saved-and-applied"
}

type accPostProcessResult struct {
	resolved int
	failed   int
	err      error
}

// accMessagePullPostProcess 是 message-pull 路径的 NEL 注册和主动查询后处理。
// 在 applyEdgeAccUpdate() 保存 ACC 配置后，补充 applyEdgeAccConfig() 中缺失的步骤：
// 1. 注册本地设备 NEL 到 MQTT Gateway
// 2. 强制刷新 MQTT 设备缓存
// 3. 主动查询每个出口 SN 的 NEL
func (s *supervisor) accMessagePullPostProcess(parent context.Context, raw map[string]any, snsByGroup map[string]string) accPostProcessResult {
	ctx := parent
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	result := accPostProcessResult{}

	// Step 1: 提取 localNEL 并注册到 MQTT Gateway
	localNEL := firstNonEmptyAny(raw, "localNel", "local_nel", "nel", "ecAddr", "ec_addr")
	localNELSource := "edge-acc-payload"
	if localNEL == "" {
		s.mu.Lock()
		cachedNEL := strings.TrimSpace(s.lastNELRaw)
		s.mu.Unlock()
		if cachedNEL != "" {
			localNEL = cachedNEL
			localNELSource = "last-resolved-nel"
		}
	}
	if localNEL != "" {
		if err := s.reportNELAddressToLocalGateway(localNEL, raw); err != nil {
			s.writeJSONSnapshot("acc-message-pull-postprocess.json", map[string]any{
				"time":           time.Now().Format(time.RFC3339Nano),
				"stage":          "registerNel",
				"localNEL":       localNEL,
				"localNELSource": localNELSource,
				"error":          err.Error(),
			})
		} else {
			s.writeJSONSnapshot("acc-message-pull-postprocess.json", map[string]any{
				"time":           time.Now().Format(time.RFC3339Nano),
				"stage":          "registerNel",
				"localNEL":       localNEL,
				"localNELSource": localNELSource,
				"status":         "ok",
			})
		}
	}

	// Step 2: 强制刷新 MQTT 设备缓存
	if err := s.routeResolver.triggerMQTTQueryDevices(ctx); err != nil {
		result.err = err
		return result
	}

	// Step 3: 并发预热每个出口 SN 的 NEL/route label。
	resolvedItems, unresolvedItems := resolveACCExitTargetsConcurrently(ctx, snsByGroup, s.resolveEdgeAccTarget)
	for _, item := range resolvedItems {
		s.writeJSONSnapshot("acc-message-pull-postprocess.json", map[string]any{
			"time":       time.Now().Format(time.RFC3339Nano),
			"stage":      "resolveNEL",
			"sn":         item.SN,
			"group":      item.Group,
			"status":     "resolved",
			"nel":        item.NEL,
			"route40":    item.Route40,
			"routeLabel": item.RouteLabel,
		})
	}
	for _, item := range unresolvedItems {
		s.writeJSONSnapshot("acc-message-pull-postprocess.json", map[string]any{
			"time": time.Now().Format(time.RFC3339Nano), "stage": "resolveNEL",
			"sn": item.SN, "group": item.Group, "status": "failed", "error": item.Reason,
		})
	}
	result.resolved = len(resolvedItems)
	result.failed = len(unresolvedItems)
	if result.failed > 0 {
		s.startRouteDependencyFinalizeIfActive(fmt.Sprintf("ACC message pull: required exit routes pending success=%d failed=%d", result.resolved, result.failed))
		result.err = fmt.Errorf("acc message pull postprocess failed: success=%d failed=%d", result.resolved, result.failed)
	}
	return result
}

func extractPushConfigAdvanced(data map[string]any, msgType string) (map[string]any, string, string) {
	// Priority for connect-related types.
	connectType := isConnectMessageType(msgType)
	nonConnectType := isKnownNonConnectType(msgType)
	if nonConnectType {
		return nil, "", "non-connect-type:" + msgType
	}
	// direct payload
	if hasSaseLinks(data) {
		return data, "direct", ""
	}
	candidates := collectCandidateMaps(data, 6)
	sort.SliceStable(candidates, func(i, j int) bool {
		return len(candidates[i].path) < len(candidates[j].path)
	})
	for _, c := range candidates {
		if hasSaseLinks(c.obj) {
			return c.obj, "nested-" + c.path, ""
		}
	}
	// parse JSON string from common keys recursively
	for _, c := range candidates {
		for k, v := range c.obj {
			raw, ok := v.(string)
			if !ok || strings.TrimSpace(raw) == "" {
				continue
			}
			var nested map[string]any
			if err := json.Unmarshal([]byte(raw), &nested); err == nil && hasSaseLinks(nested) {
				path := c.path
				if path != "" {
					path += "."
				}
				return nested, "json-" + path + k, ""
			}
		}
	}
	if connectType {
		return nil, "", "connect-type-but-no-links:" + msgType
	}
	return nil, "", "no-connect-links-found"
}

func extractAccConfigAdvanced(root map[string]any) (edgeAccConfigUpdate, map[string]any, bool) {
	if root == nil {
		return edgeAccConfigUpdate{}, nil, false
	}
	// 直接尝试
	if hasAccGroups(root) {
		if req, ok := toEdgeAccConfig(root); ok {
			return req, root, true
		}
	}
	// 遍历候选
	candidates := collectCandidateMaps(root, 6)
	sort.SliceStable(candidates, func(i, j int) bool {
		return len(candidates[i].path) < len(candidates[j].path)
	})
	for _, c := range candidates {
		if hasAccGroups(c.obj) {
			if req, ok := toEdgeAccConfig(c.obj); ok {
				return req, c.obj, true
			}
		}
		// 兼容 data 为字符串 JSON
		for _, v := range c.obj {
			if s, ok := v.(string); ok && strings.ContainsAny(s, "{[") {
				var nested map[string]any
				if err := json.Unmarshal([]byte(s), &nested); err == nil && hasAccGroups(nested) {
					if req, ok := toEdgeAccConfig(nested); ok {
						return req, nested, true
					}
				}
			}
		}
	}
	return edgeAccConfigUpdate{}, nil, false
}

func extractVNetIPUpdateAdvanced(root map[string]any) (edgeVNetIPUpdate, map[string]any, bool) {
	if root == nil {
		return edgeVNetIPUpdate{}, nil, false
	}
	if hasVNetExportEdge(root) {
		if req, ok := toEdgeVNetIPUpdate(root); ok {
			return req, root, true
		}
	}
	candidates := collectCandidateMaps(root, 6)
	sort.SliceStable(candidates, func(i, j int) bool {
		return len(candidates[i].path) < len(candidates[j].path)
	})
	for _, c := range candidates {
		if hasVNetExportEdge(c.obj) {
			if req, ok := toEdgeVNetIPUpdate(c.obj); ok {
				return req, c.obj, true
			}
		}
		for _, v := range c.obj {
			if s, ok := v.(string); ok && strings.ContainsAny(s, "{[") {
				var nested map[string]any
				if err := json.Unmarshal([]byte(s), &nested); err == nil && hasVNetExportEdge(nested) {
					if req, ok := toEdgeVNetIPUpdate(nested); ok {
						return req, nested, true
					}
				}
			}
		}
	}
	return edgeVNetIPUpdate{}, nil, false
}

func hasVNetExportEdge(m map[string]any) bool {
	if m == nil {
		return false
	}
	if _, ok := m["exportEdge"]; ok {
		return true
	}
	if vnet, ok := m["vnetIp"].(map[string]any); ok {
		if _, ok := vnet["exportEdge"]; ok {
			return true
		}
	}
	if data, ok := m["data"].(map[string]any); ok {
		return hasVNetExportEdge(data)
	}
	return false
}

func toEdgeVNetIPUpdate(m map[string]any) (edgeVNetIPUpdate, bool) {
	tryDecode := func(v any) (edgeVNetIPUpdate, bool) {
		b, err := json.Marshal(v)
		if err != nil {
			return edgeVNetIPUpdate{}, false
		}
		var req edgeVNetIPUpdate
		if json.Unmarshal(b, &req) == nil && len(req.ExportEdge) > 0 {
			return req, true
		}
		return edgeVNetIPUpdate{}, false
	}
	if req, ok := tryDecode(m); ok {
		return req, true
	}
	if vnet, ok := m["vnetIp"]; ok {
		if req, ok := tryDecode(vnet); ok {
			return req, true
		}
	}
	if data, ok := m["data"]; ok {
		if req, ok := tryDecode(data); ok {
			return req, true
		}
		if nested, ok := data.(map[string]any); ok {
			if req, ok := tryDecode(nested["vnetIp"]); ok {
				return req, true
			}
		}
	}
	return edgeVNetIPUpdate{}, false
}

func intOfAny(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, false
		}
		return int(i), true
	case string:
		i, err := strconv.Atoi(strings.TrimSpace(n))
		if err != nil {
			return 0, false
		}
		return i, true
	default:
		return 0, false
	}
}

func toJSONObject(v any) map[string]any {
	b, err := json.Marshal(v)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return map[string]any{}
	}
	return out
}

func hasAccGroups(m map[string]any) bool {
	if m == nil {
		return false
	}
	if _, ok := m["groups"]; ok {
		return true
	}
	// 常见包裹
	if data, ok := m["data"].(map[string]any); ok {
		if _, ok := data["groups"]; ok {
			return true
		}
	}
	return false
}

func toEdgeAccConfig(m map[string]any) (edgeAccConfigUpdate, bool) {
	// 尝试直接反序列化
	b, err := json.Marshal(m)
	if err == nil {
		var req edgeAccConfigUpdate
		if json.Unmarshal(b, &req) == nil && len(req.Groups) > 0 {
			return req, true
		}
	}
	// 尝试 data 节点
	if data, ok := m["data"]; ok {
		b, _ := json.Marshal(data)
		var req edgeAccConfigUpdate
		if json.Unmarshal(b, &req) == nil && len(req.Groups) > 0 {
			return req, true
		}
	}
	return edgeAccConfigUpdate{}, false
}

type candidateMap struct {
	path string
	obj  map[string]any
}

func collectCandidateMaps(root map[string]any, maxDepth int) []candidateMap {
	out := make([]candidateMap, 0, 32)
	seen := map[*map[string]any]struct{}{}
	var walk func(m map[string]any, path string, depth int)
	walk = func(m map[string]any, path string, depth int) {
		if m == nil || depth > maxDepth {
			return
		}
		out = append(out, candidateMap{path: path, obj: m})
		for k, v := range m {
			if nested, ok := v.(map[string]any); ok {
				ref := &nested
				if _, ok := seen[ref]; ok {
					continue
				}
				seen[ref] = struct{}{}
				npath := k
				if path != "" {
					npath = path + "." + k
				}
				walk(nested, npath, depth+1)
				continue
			}
			if arr, ok := v.([]any); ok {
				for i, iv := range arr {
					nested, ok := iv.(map[string]any)
					if !ok {
						continue
					}
					npath := fmt.Sprintf("%s[%d]", k, i)
					if path != "" {
						npath = path + "." + npath
					}
					walk(nested, npath, depth+1)
				}
			}
		}
	}
	walk(root, "", 0)
	return out
}

func isConnectMessageType(msgType string) bool {
	t := strings.ToUpper(strings.TrimSpace(msgType))
	switch t {
	case "EDGE_NODE_CONNECTION", "EDGE_NODE_ACCELERATION", "NODE_TUNNEL", "EDGE_NODE_EXPORT":
		return true
	default:
		return false
	}
}

func isKnownNonConnectType(msgType string) bool {
	t := strings.ToUpper(strings.TrimSpace(msgType))
	switch t {
	case "BLACK_WHITE", "EDGE_VNET_IP", "LICENSE_ACCELERATION", "LICENSE_CONNECTION", "LICENSE_NODE", "CLIENT_PACKAGE":
		return true
	default:
		return false
	}
}

func (s *supervisor) appendMessageHistory(raw map[string]any, msgType, matchedPath string, isConnectCandidate bool, rejectReason string) {
}

func mapKeysOf(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (s *supervisor) fetchPushConfigFromPackage(msg map[string]any) (map[string]any, string, error) {
	body, _, err := s.fetchPackageArchiveBytesFromMessage(msg)
	if err != nil {
		return nil, "", err
	}
	cfg, typ, err := findPushConfigInTarGz(body)
	if err != nil {
		return nil, "", err
	}
	return cfg, "pkg-tgz-" + typ, nil
}

// unwrapPolicyEnvelope detects and unwraps the `{body, method, serviceUrl}`
// policy payload envelope. The real policy document is embedded as a
// JSON-encoded string under the "body" key. Returns the unwrapped payload,
// a descriptive source label and true when the envelope was recognized.
func unwrapPolicyEnvelope(content map[string]any) (map[string]any, string, bool) {
	if content == nil {
		return nil, "", false
	}
	rawBody, ok := content["body"].(string)
	if !ok {
		return nil, "", false
	}
	trimmed := strings.TrimSpace(rawBody)
	if trimmed == "" || (!strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[")) {
		return nil, "", false
	}
	var inner map[string]any
	if err := json.Unmarshal([]byte(trimmed), &inner); err != nil || len(inner) == 0 {
		return nil, "", false
	}
	return inner, "message.content.body.json", true
}

func (s *supervisor) fetchPolicyPayloadFromMessage(msg map[string]any, msgType string) (map[string]any, string, policyPackageSnapshot, error) {
	// Some policy messages (e.g. IP_GROUP / PORT_GROUP) wrap the real payload
	// inside a `{body, method, serviceUrl}` envelope. The "body" itself is a
	// JSON-encoded string. When that happens we must unwrap it before passing
	// the payload to the policy decoders, otherwise they see only the
	// envelope and produce zero rules.
	if direct, ok := msg["content"].(map[string]any); ok && len(direct) > 0 {
		if unwrapped, source, ok := unwrapPolicyEnvelope(direct); ok {
			snap := policyPackageSnapshot{
				MsgType:  msgType,
				Selected: source,
				Candidates: []policyPackageCandidate{
					{Name: source, Keys: mapKeysOf(unwrapped), Data: unwrapped},
				},
			}
			return unwrapped, source, snap, nil
		}
		return direct, "message.content", policyPackageSnapshot{
			MsgType:  msgType,
			Selected: "message.content",
			Candidates: []policyPackageCandidate{
				{Name: "message.content", Keys: mapKeysOf(direct), Data: direct},
			},
		}, nil
	}
	if raw, ok := msg["content"].(string); ok && strings.TrimSpace(raw) != "" {
		var direct map[string]any
		if err := json.Unmarshal([]byte(raw), &direct); err == nil && len(direct) > 0 {
			return direct, "message.content.json", policyPackageSnapshot{
				MsgType:  msgType,
				Selected: "message.content.json",
				Candidates: []policyPackageCandidate{
					{Name: "message.content.json", Keys: mapKeysOf(direct), Data: direct},
				},
			}, nil
		}
	}
	body, fullURL, err := s.fetchPackageArchiveBytesFromMessage(msg)
	if err != nil {
		return nil, "", policyPackageSnapshot{MsgType: msgType}, err
	}
	payload, source, snapshot, err := extractPolicyPackageFromTarGz(body, msgType)
	if err != nil {
		return nil, "", snapshot, err
	}
	if err := s.persistBlackWhitePolicyPackageFiles(body, msgType, payload); err != nil {
		return nil, "", snapshot, err
	}
	if strings.TrimSpace(fullURL) != "" {
		snapshot.Selected = source
	}
	return payload, source, snapshot, nil
}

func (s *supervisor) persistBlackWhitePolicyPackageFiles(archiveBytes []byte, msgType string, payload map[string]any) error {
	if s == nil || strings.ToUpper(strings.TrimSpace(msgType)) != "BLACK_WHITE" {
		return nil
	}
	runtimeDir := strings.TrimSpace(s.cfg.runtimeDir)
	if runtimeDir == "" || len(archiveBytes) == 0 || payload == nil {
		return nil
	}
	refs := collectBlackWhitePolicyFileRefs(payload)
	if len(refs) == 0 {
		return nil
	}
	count, err := persistPolicyArchiveRefsToDir(archiveBytes, refs, filepath.Join(runtimeDir, "conf.d"))
	if err != nil {
		return fmt.Errorf("persist black-white policy files: %w", err)
	}
	if count > 0 {
		hostInfof("black-white policy files persisted: count=%d dir=%s", count, filepath.Join(runtimeDir, "conf.d"))
	}
	return nil
}

func collectBlackWhitePolicyFileRefs(payload map[string]any) map[string]string {
	groups, _ := payload["groups"].([]any)
	if len(groups) == 0 {
		return nil
	}
	refs := make(map[string]string)
	for _, item := range groups {
		group, ok := item.(map[string]any)
		if !ok {
			continue
		}
		for _, key := range []string{"whiteDomain", "blackDomain", "whiteDns", "whiteIp", "blackIp", "whitePort", "blackPort"} {
			ref, _ := group[key].(string)
			ref = strings.TrimSpace(ref)
			if ref == "" {
				continue
			}
			base, ok := safePolicyArchiveFileBase(ref)
			if !ok {
				continue
			}
			refs[normalizePolicyArchiveName(ref)] = base
			refs[strings.ToLower(base)] = base
		}
	}
	if len(refs) == 0 {
		return nil
	}
	return refs
}

func persistPolicyArchiveRefsToDir(archiveBytes []byte, refs map[string]string, dir string) (int, error) {
	if len(refs) == 0 || strings.TrimSpace(dir) == "" {
		return 0, nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(archiveBytes))
	if err != nil {
		return 0, fmt.Errorf("gzip open: %w", err)
	}
	defer zr.Close()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	tr := tar.NewReader(zr)
	written := make(map[string]struct{}, len(refs))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return len(written), fmt.Errorf("tar read: %w", err)
		}
		if hdr == nil || hdr.FileInfo().IsDir() {
			continue
		}
		targetName, ok := refs[normalizePolicyArchiveName(hdr.Name)]
		if !ok {
			if base, baseOK := safePolicyArchiveFileBase(hdr.Name); baseOK {
				targetName, ok = refs[strings.ToLower(base)]
			}
		}
		if !ok {
			continue
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return len(written), fmt.Errorf("%s: read error: %w", hdr.Name, err)
		}
		targetPath := filepath.Join(dir, targetName)
		if err := os.WriteFile(targetPath, b, 0o644); err != nil {
			return len(written), fmt.Errorf("%s: write error: %w", targetName, err)
		}
		written[targetName] = struct{}{}
	}
	return len(written), nil
}

func normalizePolicyArchiveName(name string) string {
	name = strings.ReplaceAll(strings.TrimSpace(name), "\\", "/")
	name = path.Clean(name)
	if name == "." {
		return ""
	}
	return strings.ToLower(name)
}

func safePolicyArchiveFileBase(name string) (string, bool) {
	normalized := strings.ReplaceAll(strings.TrimSpace(name), "\\", "/")
	normalized = path.Clean(normalized)
	if normalized == "" {
		return "", false
	}
	base := path.Base(normalized)
	if base == "" || base == "." || base == ".." || strings.Contains(base, "/") || strings.Contains(base, "\\") {
		return "", false
	}
	return base, true
}

func (s *supervisor) fetchPackageArchiveBytesFromMessage(msg map[string]any) ([]byte, string, error) {
	pkgObj, ok := msg["pkg"].(map[string]any)
	if !ok {
		return nil, "", fmt.Errorf("pkg missing")
	}
	path, _ := pkgObj["path"].(string)
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, "", fmt.Errorf("pkg.path missing")
	}
	var host string
	if hosts, ok := pkgObj["hosts"].([]any); ok && len(hosts) > 0 {
		if h, ok := hosts[0].(string); ok {
			host = strings.TrimSpace(h)
		}
	}
	if host == "" {
		host = strings.TrimRight(s.cfg.ctrlAPIBaseURL, "/")
	}
	fullURL, err := url.JoinPath(strings.TrimRight(host, "/"), path)
	if err != nil {
		if strings.HasPrefix(path, "/") {
			fullURL = strings.TrimRight(host, "/") + path
		} else {
			fullURL = strings.TrimRight(host, "/") + "/" + path
		}
	}
	req, err := http.NewRequest(http.MethodGet, fullURL, nil)
	if err != nil {
		return nil, "", err
	}
	if s.cfg.ctrlSecret == "" {
		_ = s.ensureCtrlSecret()
	}
	s.fillCtrlSignHeaders(req, true)
	client := newBusinessHTTPClient(30 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fullURL, fmt.Errorf("package fetch status %d", resp.StatusCode)
	}
	return body, fullURL, nil
}

func findPushConfigInTarGz(archiveBytes []byte) (map[string]any, string, error) {
	zr, err := gzip.NewReader(bytes.NewReader(archiveBytes))
	if err != nil {
		return nil, "", fmt.Errorf("gzip open: %w", err)
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", fmt.Errorf("tar read: %w", err)
		}
		if hdr == nil || hdr.FileInfo().IsDir() {
			continue
		}
		name := strings.ToLower(filepath.Base(hdr.Name))
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal(b, &obj); err != nil {
			continue
		}
		if hasSaseLinks(obj) {
			return obj, hdr.Name, nil
		}
		// nested key common patterns
		for _, k := range []string{"data", "content", "payload", "config"} {
			if nested, ok := obj[k].(map[string]any); ok && hasSaseLinks(nested) {
				return nested, hdr.Name + "#" + k, nil
			}
		}
		// check ACC config (groups.exportList)
		if hasAccGroups(obj) {
			return obj, hdr.Name, nil
		}
		for _, k := range []string{"data", "content", "payload", "config"} {
			if nested, ok := obj[k].(map[string]any); ok && hasAccGroups(nested) {
				return nested, hdr.Name + "#" + k, nil
			}
		}
	}
	return nil, "", fmt.Errorf("no links payload found in package")
}

func (s *supervisor) pullCtrlMessage(parent context.Context) (map[string]any, error) {
	if err := s.assertCtrlIdentityReady(); err != nil {
		return nil, err
	}
	base := strings.TrimRight(s.cfg.ctrlAPIBaseURL, "/")
	u := base + "/msg/v1/message/pull"
	timeout := 130 * time.Second
	startedAt := time.Now()
	hostDebugf("message pull start: url=%s timeoutMs=%d", u, timeout/time.Millisecond)
	// message pull is a long-poll endpoint and must not inherit the global
	// 10s business API client timeout.
	client := newBusinessHTTPClient(timeout)
	reqCtx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	if s.cfg.ctrlSecret == "" {
		_ = s.ensureCtrlSecret()
	}
	s.fillCtrlSignHeaders(req, true)

	resp, err := client.Do(req)
	if err != nil {
		hostWarnf("message pull failed: costMs=%d err=%v", time.Since(startedAt).Milliseconds(), err)
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		hostWarnf("message pull failed: costMs=%d http=%d bodyBytes=%d", time.Since(startedAt).Milliseconds(), resp.StatusCode, len(body))
		return nil, fmt.Errorf("message pull status %d: %s", resp.StatusCode, string(body))
	}
	var envelope struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		hostWarnf("message pull failed: costMs=%d decode=envelope err=%v bodyBytes=%d", time.Since(startedAt).Milliseconds(), err, len(body))
		return nil, fmt.Errorf("decode message pull: %w", err)
	}
	if envelope.Code != 0 {
		hostWarnf("message pull failed: costMs=%d bizCode=%d message=%q", time.Since(startedAt).Milliseconds(), envelope.Code, envelope.Message)
		return nil, fmt.Errorf("message pull biz code=%d message=%s", envelope.Code, envelope.Message)
	}
	if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		hostDebugf("message pull done: costMs=%d http=%d bizCode=%d empty=true", time.Since(startedAt).Milliseconds(), resp.StatusCode, envelope.Code)
		return map[string]any{}, nil
	}
	var data map[string]any
	if err := json.Unmarshal(envelope.Data, &data); err != nil {
		hostWarnf("message pull failed: costMs=%d decode=data err=%v dataBytes=%d", time.Since(startedAt).Milliseconds(), err, len(envelope.Data))
		return nil, fmt.Errorf("decode message pull data: %w", err)
	}
	hostDebugf(
		"message pull done: costMs=%d http=%d bizCode=%d empty=false type=%q uuid=%q",
		time.Since(startedAt).Milliseconds(),
		resp.StatusCode,
		envelope.Code,
		strings.TrimSpace(fmt.Sprintf("%v", data["type"])),
		strings.TrimSpace(fmt.Sprintf("%v", data["uuid"])),
	)
	return data, nil
}

func (s *supervisor) confirmCtrlMessage(parent context.Context, uuid string, code string, msg string) (map[string]any, error) {
	if err := s.assertCtrlIdentityReady(); err != nil {
		return nil, err
	}
	base := strings.TrimRight(s.cfg.ctrlAPIBaseURL, "/")
	u := base + "/msg/v1/message/confirm"
	reqBody, _ := json.Marshal(map[string]any{
		"uuid":    uuid,
		"pkgStat": true,
		"code":    code,
		"message": func() string {
			if strings.TrimSpace(msg) != "" {
				return msg
			}
			if code == "0" {
				return "ok"
			}
			return "apply-acc-failed"
		}(),
	})
	reqCtx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, u, bytes.NewReader(reqBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if s.cfg.ctrlSecret == "" {
		_ = s.ensureCtrlSecret()
	}
	s.fillCtrlSignHeaders(req, true)

	resp, err := s.outboundHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("message confirm status %d: %s", resp.StatusCode, string(body))
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode message confirm: %w", err)
	}
	if v, ok := out["code"]; ok {
		if c := fmt.Sprintf("%v", v); c != "0" {
			return nil, fmt.Errorf("message confirm biz code=%v message=%v", out["code"], out["message"])
		}
	}
	return out, nil
}

func extractMessageUUID(data map[string]any) string {
	if data == nil {
		return ""
	}
	if v, ok := data["uuid"].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}
