package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	accWhiteDomainResolveTimeout   = 5 * time.Second
	accWhiteDomainRefreshInterval  = 5 * time.Minute
	accWhiteDomainRetryInterval    = 30 * time.Second
	accWhiteDomainPoolSnapshotFile = "acc-white-domain-ip-pool.json"
)

// whiteDomainPoolPendingError is a dependency wait, not a generic Core
// configuration failure. Keeping a distinct type prevents async whiteDns
// refreshes from being collapsed into CORE_CONFIG by background apply code.
type whiteDomainPoolPendingError struct {
	ConnectionGeneration uint64
	Reason               string
}

func (e *whiteDomainPoolPendingError) Error() string {
	if e == nil {
		return "white-domain pool pending"
	}
	reason := strings.TrimSpace(e.Reason)
	if reason == "" {
		reason = "protected whiteDns pool is not ready"
	}
	return reason
}

func isWhiteDomainPoolPendingError(err error) bool {
	var pending *whiteDomainPoolPendingError
	return errors.As(err, &pending)
}

type staleConnectionGenerationError struct {
	Expected uint64
	Current  uint64
}

func (e *staleConnectionGenerationError) Error() string {
	if e == nil {
		return "stale connection generation"
	}
	return fmt.Sprintf("stale connection generation: expected=%d current=%d", e.Expected, e.Current)
}

func isStaleConnectionGenerationError(err error) bool {
	var stale *staleConnectionGenerationError
	return errors.As(err, &stale)
}

func isFlowOverL3PayloadMode(payloadMode string) bool {
	mode, err := normalizeGLXDataPayloadMode(payloadMode)
	return err == nil && mode == "flow_over_l3"
}

func (s *supervisor) usesLegacyWhiteDomainIPPool() bool {
	return s == nil || !isFlowOverL3PayloadMode(s.cfg.glxDataPayloadMode)
}

func (s *supervisor) retireFlowL3WhiteDomainIPPool() error {
	if s == nil || s.usesLegacyWhiteDomainIPPool() {
		return nil
	}
	s.mu.Lock()
	coordinator := s.whiteDomainRefreshCoordinator
	s.whiteDomainRefreshCoordinator = nil
	s.mu.Unlock()
	if coordinator != nil {
		coordinator.stop()
	}
	runtimeDir := strings.TrimSpace(s.cfg.runtimeDir)
	if runtimeDir == "" {
		return nil
	}
	err := os.Remove(filepath.Join(runtimeDir, accWhiteDomainPoolSnapshotFile))
	if err == nil {
		hostInfof("retired legacy FlowL3 white-domain pool snapshot")
		return nil
	}
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func whiteDomainPoolBlocksGlobalConnect(payloadMode string, required, ready bool) bool {
	if !required || ready {
		return false
	}
	if !isFlowOverL3PayloadMode(payloadMode) {
		// An invalid mode is handled by normal config validation; fail closed if
		// this helper is reached before that validation.
		return true
	}
	return false
}

// maybeWakeRawWhiteDomainReadiness handles a status-only recovery: the DNS
// answer can remain the same while its expired/retained deadline becomes live
// again. That must wake a raw_ip cold-start retry, but must not force a Flow
// mode Core reload when the rule content did not change.
func shouldWakeRawWhiteDomainReadiness(payloadMode, connState, appliedPoolGeneration string, state accWhiteDomainPoolState, now time.Time) bool {
	if isFlowOverL3PayloadMode(payloadMode) || strings.TrimSpace(connState) != "WHITE_DNS_REFRESHING" || appliedPoolGeneration != state.PoolGeneration {
		return false
	}
	required, ready, _ := whiteDomainPoolReadinessFromState(state, now)
	return required && ready
}

func (s *supervisor) maybeWakeRawWhiteDomainReadiness(coordinator *WhiteDomainRefreshCoordinator, state accWhiteDomainPoolState) {
	if s == nil || coordinator == nil || isFlowOverL3PayloadMode(s.cfg.glxDataPayloadMode) {
		return
	}
	s.mu.Lock()
	connState := strings.TrimSpace(s.connState)
	s.mu.Unlock()
	if !s.isConnectionGenerationCurrent(state.ConnectionGeneration) {
		return
	}
	if !shouldWakeRawWhiteDomainReadiness(s.cfg.glxDataPayloadMode, connState, coordinator.appliedPoolGeneration(), state, time.Now().UTC()) {
		return
	}
	_, _, reason := whiteDomainPoolReadinessFromState(state, time.Now().UTC())
	hostInfof("white-domain readiness recovered without pool content change: connectionGeneration=%d poolGeneration=%s reason=%s", state.ConnectionGeneration, state.PoolGeneration, firstNonEmpty(reason, "active answer"))
	connectionGeneration := state.ConnectionGeneration
	go func() {
		if !s.isConnectionGenerationCurrent(connectionGeneration) {
			return
		}
		if err := s.tryApplyDataPlaneAfterRuntimeUpdate("acc-white-domain-refresh-ready"); err != nil {
			s.handleBackgroundDataPlaneApplyError("acc-white-domain-refresh-ready", err)
		}
	}()
}

type accResolvedWhiteDomainRule struct {
	Domain         string
	CIDR           string
	Proxy          string
	ExitCode       string
	ExitSN         string
	Generation     uint64
	UpstreamUsed   string
	QueryPath      string
	RouteExt       uint8
	RouteLabel     uint32
	NEL            string
	TTLSeconds     uint32
	FirstSeen      time.Time
	LastSeen       time.Time
	ExpiresAt      time.Time
	RetainUntil    time.Time
	NextRefreshAt  time.Time
	DegradedReason string
}

type accWhiteDomainCandidate struct {
	Domain     string
	Proxy      string
	Servers    []string
	ExitCode   string
	ExitSN     string
	Generation uint64
}

type accWhiteDomainIPResolver func(context.Context, accWhiteDomainCandidate) (accWhiteDomainResolveResult, error)

func (s *supervisor) withACCWhiteDomainIPRules(ctx accRoutingContext, runtimeRules runtimePolicyRules, bypasses ...controlPlaneBypassTargets) accRoutingContext {
	if s != nil && !s.usesLegacyWhiteDomainIPPool() {
		ctx.DynamicWhiteDomainRules = nil
		ctx.DynamicWhiteDomainCIDRs = nil
		return ctx
	}
	candidates := buildACCWhiteDomainCandidates(ctx, runtimeRules, s.resolveACCDataFile, bypasses...)
	resolver := protectedACCWhiteDomainIPResolver(nil)
	if s != nil {
		resolver = s.accWhiteDomainIPResolver()
	}
	resolver = blockControlPlaneWhiteDomainAnswers(resolver, bypasses...)
	if s == nil {
		ctx.DynamicWhiteDomainRules = resolveACCWhiteDomainCandidates(context.Background(), candidates, resolver)
		ctx.DynamicWhiteDomainCIDRs = accResolvedWhiteDomainCIDRs(ctx.DynamicWhiteDomainRules)
		return ctx
	}

	connectionGeneration := s.currentConnectionGeneration()
	if !s.isConnectionGenerationCurrent(connectionGeneration) {
		hostInfof("white-domain render skipped before resolve: stale connection generation=%d current=%d", connectionGeneration, s.currentConnectionGeneration())
		return ctx
	}
	coordinator := s.getWhiteDomainRefreshCoordinator()
	retained := s.retainedACCWhiteDomainIPRules(time.Now().UTC())
	state := coordinator.resolve(
		context.Background(), connectionGeneration, candidates, resolver, s.isConnectionGenerationCurrent,
		func(updated accWhiteDomainPoolState) {
			if s.isConnectionGenerationCurrent(updated.ConnectionGeneration) {
				s.writeACCWhiteDomainIPPoolSnapshot(updated)
				s.maybeWakeRawWhiteDomainReadiness(coordinator, updated)
			} else {
				hostWarnf("discarding stale white-domain state callback: code=STALE_WHITE_DNS_GENERATION snapshotConnectionGeneration=%d currentConnectionGeneration=%d poolGeneration=%s", updated.ConnectionGeneration, s.currentConnectionGeneration(), updated.PoolGeneration)
			}
		},
		func() error {
			return s.tryApplyDataPlaneAfterRuntimeUpdate("acc-white-domain-refresh-changed")
		},
		retained,
	)
	// resolve may have raced a connection-generation transition. Never render
	// an old pool into a new config; use the coordinator's current coherent
	// snapshot or fail closed for this render.
	if current, ok := coordinator.snapshotForConnection(time.Now().UTC(), connectionGeneration); ok {
		state = current
	} else {
		hostWarnf("white-domain render observed stale coordinator state: code=STALE_WHITE_DNS_GENERATION connectionGeneration=%d current=%d", state.ConnectionGeneration, connectionGeneration)
		state = accWhiteDomainPoolState{
			ConnectionGeneration: connectionGeneration,
			CandidateGeneration:  hashACCWhiteDomainCandidates(candidates),
			Degraded:             len(candidates) > 0,
			DegradedReason:       "stale_white_dns_generation",
		}
	}
	if len(candidates) == 0 {
		state.Degraded = false
		state.DegradedReason = "no_candidates"
	}
	ctx.DynamicWhiteDomainRules = state.Rules
	ctx.DynamicWhiteDomainCIDRs = accResolvedWhiteDomainCIDRs(state.Rules)
	s.writeACCWhiteDomainIPPoolSnapshot(state)
	hostInfof(
		"ACC white-domain real-IP pool ready: candidateGeneration=%s poolGeneration=%s candidates=%d rules=%d cidrs=%d degraded=%t nextRefreshAt=%s",
		state.CandidateGeneration, state.PoolGeneration, len(candidates), len(state.Rules), len(ctx.DynamicWhiteDomainCIDRs), state.Degraded, formatOptionalRFC3339(state.NextRefreshAt),
	)
	return ctx
}

func blockControlPlaneWhiteDomainAnswers(resolver accWhiteDomainIPResolver, bypasses ...controlPlaneBypassTargets) accWhiteDomainIPResolver {
	var blocked []netip.Prefix
	for _, bypass := range bypasses {
		for _, raw := range bypass.CIDRs {
			if prefix, ok := parsePolicyPrefix(raw); ok {
				blocked = append(blocked, prefix)
			}
		}
	}
	if len(blocked) == 0 || resolver == nil {
		return resolver
	}
	return func(ctx context.Context, candidate accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
		result, err := resolver(ctx, candidate)
		if err != nil {
			return result, err
		}
		filtered := result.Answers[:0]
		for _, answer := range result.Answers {
			isBlocked := false
			for _, prefix := range blocked {
				if prefix.Contains(answer.IP.Unmap()) {
					isBlocked = true
					break
				}
			}
			if !isBlocked {
				filtered = append(filtered, answer)
			}
		}
		result.Answers = filtered
		if len(result.Answers) == 0 {
			return accWhiteDomainResolveResult{}, fmt.Errorf("protected core dns answers overlap UgreenConnect control-plane bypass")
		}
		return result, nil
	}
}

func (s *supervisor) getWhiteDomainRefreshCoordinator() *WhiteDomainRefreshCoordinator {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.whiteDomainRefreshCoordinator == nil {
		s.whiteDomainRefreshCoordinator = newWhiteDomainRefreshCoordinator()
	}
	return s.whiteDomainRefreshCoordinator
}

func (s *supervisor) accWhiteDomainIPResolver() accWhiteDomainIPResolver {
	return protectedACCWhiteDomainIPResolver(s.resolveACCWhiteDomainViaProtectedCore)
}

func protectedACCWhiteDomainIPResolver(protected accWhiteDomainIPResolver) accWhiteDomainIPResolver {
	return func(ctx context.Context, candidate accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
		if protected == nil {
			return accWhiteDomainResolveResult{}, fmt.Errorf("protected core dns resolver unavailable; direct UDP fallback is disabled")
		}
		result, err := protected(ctx, candidate)
		if err != nil {
			return accWhiteDomainResolveResult{}, fmt.Errorf("protected core dns failed; direct UDP fallback is disabled: %w", err)
		}
		if len(filterACCWhiteDomainDNSAnswers(result.Answers)) == 0 {
			if len(result.Answers) > 0 {
				return accWhiteDomainResolveResult{}, fmt.Errorf("protected core dns returned no trusted answers: %s", formatWhiteDomainDNSAnswers(result.Answers))
			}
			return accWhiteDomainResolveResult{}, fmt.Errorf("protected core dns returned no answers")
		}
		return result, nil
	}
}

func (s *supervisor) retainedACCWhiteDomainIPRules(now time.Time) []accResolvedWhiteDomainRule {
	if s == nil {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(s.cfg.runtimeDir, accWhiteDomainPoolSnapshotFile))
	if err != nil {
		return nil
	}
	var snapshot struct {
		Rules []struct {
			Domain         string `json:"domain"`
			Proxy          string `json:"proxy"`
			CIDR           string `json:"cidr"`
			ExitCode       string `json:"exitCode"`
			ExitSN         string `json:"exitSN"`
			Generation     uint64 `json:"generation"`
			UpstreamUsed   string `json:"upstreamUsed"`
			QueryPath      string `json:"queryPath"`
			RouteExt       uint8  `json:"routeExt"`
			RouteLabel     uint32 `json:"routeLabel"`
			NEL            string `json:"nel"`
			TTLSeconds     uint32 `json:"ttlSeconds"`
			FirstSeen      string `json:"firstSeen"`
			LastSeen       string `json:"lastSeen"`
			ExpiresAt      string `json:"expiresAt"`
			RetainUntil    string `json:"retainUntil"`
			NextRefreshAt  string `json:"nextRefreshAt"`
			DegradedReason string `json:"degradedReason"`
		} `json:"rules"`
	}
	if json.Unmarshal(raw, &snapshot) != nil {
		return nil
	}
	var out []accResolvedWhiteDomainRule
	for _, item := range snapshot.Rules {
		retainUntil, err := time.Parse(time.RFC3339, item.RetainUntil)
		if err != nil || !now.Before(retainUntil) {
			continue
		}
		if _, err := netip.ParsePrefix(item.CIDR); err != nil {
			continue
		}
		firstSeen, _ := time.Parse(time.RFC3339, item.FirstSeen)
		lastSeen, _ := time.Parse(time.RFC3339, item.LastSeen)
		expiresAt, _ := time.Parse(time.RFC3339, item.ExpiresAt)
		nextRefreshAt, _ := time.Parse(time.RFC3339, item.NextRefreshAt)
		out = append(out, accResolvedWhiteDomainRule{
			Domain: item.Domain, Proxy: item.Proxy, CIDR: item.CIDR,
			ExitCode: item.ExitCode, ExitSN: item.ExitSN, Generation: item.Generation,
			UpstreamUsed: item.UpstreamUsed, QueryPath: item.QueryPath,
			RouteExt: item.RouteExt, RouteLabel: item.RouteLabel, NEL: item.NEL, TTLSeconds: item.TTLSeconds,
			FirstSeen: firstSeen, LastSeen: lastSeen, ExpiresAt: expiresAt, RetainUntil: retainUntil,
			NextRefreshAt: nextRefreshAt, DegradedReason: item.DegradedReason,
		})
	}
	return out
}

func whiteDomainPoolReadinessFromState(state accWhiteDomainPoolState, now time.Time) (required bool, ready bool, reason string) {
	if len(state.Candidates) == 0 {
		return false, true, ""
	}
	active := 0
	retained := 0
	for _, status := range state.Statuses {
		if len(status.Answers) == 0 {
			continue
		}
		if !status.ExpiresAt.IsZero() && now.Before(status.ExpiresAt) {
			active++
			continue
		}
		if !status.RetainUntil.IsZero() && now.Before(status.RetainUntil) {
			retained++
		}
	}
	// A few migration/test callers seed rules without candidate status entries.
	// Keep the same deadline semantics for that representation, but never use a
	// persisted ready boolean as a substitute for these timestamps.
	if len(state.Statuses) == 0 {
		for _, rule := range state.Rules {
			if !rule.ExpiresAt.IsZero() && now.Before(rule.ExpiresAt) {
				active++
				continue
			}
			if !rule.RetainUntil.IsZero() && now.Before(rule.RetainUntil) {
				retained++
			}
		}
	}
	if active > 0 {
		return true, true, state.DegradedReason
	}
	if retained > 0 {
		return true, false, "expired_retained"
	}
	if strings.TrimSpace(state.DegradedReason) != "" {
		return true, false, state.DegradedReason
	}
	return true, false, "white-domain pool expired"
}

func (s *supervisor) accWhiteDomainIPPoolReadiness() (required bool, ready bool, reason string) {
	if s == nil {
		return false, true, ""
	}
	now := time.Now().UTC()
	expectedConnectionGeneration := s.currentConnectionGeneration()
	s.mu.Lock()
	coordinator := s.whiteDomainRefreshCoordinator
	s.mu.Unlock()
	if coordinator != nil {
		state, ok := coordinator.snapshotForConnection(now, expectedConnectionGeneration)
		if !ok {
			reason = fmt.Sprintf("white-domain pool connection generation mismatch: snapshot=%d current=%d", state.ConnectionGeneration, expectedConnectionGeneration)
			hostWarnf("white-domain readiness rejected stale in-memory snapshot: %s poolGeneration=%s", reason, state.PoolGeneration)
			return true, false, reason
		}
		required, ready, reason = whiteDomainPoolReadinessFromState(state, now)
		hostDebugf("white-domain readiness source=coordinator connectionGeneration=%d candidateGeneration=%s poolGeneration=%s required=%t ready=%t reason=%s", state.ConnectionGeneration, state.CandidateGeneration, state.PoolGeneration, required, ready, reason)
		return required, ready, reason
	}

	// No coordinator exists only during bootstrap/restart. The file is a
	// retained seed in this narrow path, never the authoritative live state.
	return s.accWhiteDomainIPPoolDiskReadiness(expectedConnectionGeneration, now)
}

func (s *supervisor) accWhiteDomainIPPoolDiskReadiness(expectedConnectionGeneration uint64, now time.Time) (required bool, ready bool, reason string) {
	raw, err := os.ReadFile(filepath.Join(s.cfg.runtimeDir, accWhiteDomainPoolSnapshotFile))
	if err != nil {
		return false, true, ""
	}
	var snapshot struct {
		ConnectionGeneration uint64 `json:"connectionGeneration"`
		CandidateCount       int    `json:"candidateCount"`
		Reason               string `json:"degradedReason"`
		Rules                []struct {
			ExpiresAt   string `json:"expiresAt"`
			RetainUntil string `json:"retainUntil"`
		} `json:"rules"`
	}
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return true, false, "invalid white-domain pool snapshot"
	}
	if expectedConnectionGeneration != 0 && snapshot.ConnectionGeneration == 0 {
		return true, false, "white-domain pool snapshot missing connection generation"
	}
	if snapshot.ConnectionGeneration != 0 && expectedConnectionGeneration != 0 && snapshot.ConnectionGeneration != expectedConnectionGeneration {
		return true, false, fmt.Sprintf("white-domain pool connection generation mismatch: snapshot=%d current=%d", snapshot.ConnectionGeneration, expectedConnectionGeneration)
	}
	if snapshot.CandidateCount == 0 {
		return false, true, ""
	}
	active := 0
	retained := 0
	for _, rule := range snapshot.Rules {
		expiresAt, expiresErr := time.Parse(time.RFC3339, rule.ExpiresAt)
		retainUntil, retainErr := time.Parse(time.RFC3339, rule.RetainUntil)
		if expiresErr == nil && now.Before(expiresAt) {
			active++
			continue
		}
		if retainErr == nil && now.Before(retainUntil) {
			retained++
		}
	}
	if active > 0 {
		return true, true, snapshot.Reason
	}
	if retained > 0 {
		return true, false, "expired_retained"
	}
	if snapshot.Reason != "" {
		return true, false, snapshot.Reason
	}
	return true, false, "white-domain pool expired"
}

func buildACCWhiteDomainIPRules(ctx context.Context, accCtx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string, resolver accWhiteDomainIPResolver, bypasses ...controlPlaneBypassTargets) []accResolvedWhiteDomainRule {
	if resolver == nil || accCtx.Mode == accModeFullTunnel {
		return nil
	}
	candidates := buildACCWhiteDomainCandidates(accCtx, runtimeRules, resolveFile, bypasses...)
	if len(candidates) == 0 {
		return nil
	}
	return resolveACCWhiteDomainCandidates(ctx, candidates, resolver)
}

func resolveACCWhiteDomainCandidates(ctx context.Context, candidates []accWhiteDomainCandidate, resolver accWhiteDomainIPResolver) []accResolvedWhiteDomainRule {
	seenRules := map[string]struct{}{}
	out := make([]accResolvedWhiteDomainRule, 0, len(candidates))
	for _, candidate := range candidates {
		resolveCtx, cancel := context.WithTimeout(ctx, accWhiteDomainResolveTimeout)
		result, err := resolver(resolveCtx, candidate)
		cancel()
		if err != nil {
			hostWarnf("ACC white-domain resolve failed: domain=%s proxy=%s dns=%s err=%v", candidate.Domain, candidate.Proxy, strings.Join(candidate.Servers, ","), err)
			continue
		}
		filteredAnswers := filterACCWhiteDomainDNSAnswers(result.Answers)
		if len(filteredAnswers) == 0 && len(result.Answers) > 0 {
			hostWarnf("ACC white-domain resolve discarded untrusted answers: domain=%s proxy=%s dns=%s answers=%s", candidate.Domain, candidate.Proxy, strings.Join(candidate.Servers, ","), formatWhiteDomainDNSAnswers(result.Answers))
			continue
		}
		for _, answer := range filteredAnswers {
			cidr, ok := addrToHostCIDR(answer.IP)
			if !ok {
				continue
			}
			key := candidate.Proxy + "\x00" + candidate.Domain + "\x00" + cidr
			if _, ok := seenRules[key]; ok {
				continue
			}
			seenRules[key] = struct{}{}
			out = append(out, accResolvedWhiteDomainRule{
				Domain: candidate.Domain, CIDR: cidr, Proxy: candidate.Proxy,
				ExitCode: result.ExitCode, ExitSN: result.ExitSN, Generation: result.Generation,
				UpstreamUsed: result.UpstreamUsed, QueryPath: result.QueryPath,
				RouteExt: result.RouteExt, RouteLabel: result.RouteLabel, NEL: result.NEL,
				TTLSeconds: answer.TTL,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Proxy == out[j].Proxy {
			if out[i].Domain == out[j].Domain {
				return out[i].CIDR < out[j].CIDR
			}
			return out[i].Domain < out[j].Domain
		}
		return out[i].Proxy < out[j].Proxy
	})
	return out
}

var blockedWhiteDomainAnswerPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("100.63.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("ff00::/8"),
}

func filterACCWhiteDomainDNSAnswers(answers []accWhiteDomainDNSAnswer) []accWhiteDomainDNSAnswer {
	seen := make(map[netip.Addr]struct{}, len(answers))
	out := make([]accWhiteDomainDNSAnswer, 0, len(answers))
	for _, answer := range answers {
		ip := answer.IP.Unmap()
		if !isTrustedWhiteDomainAnswer(ip) {
			continue
		}
		if _, exists := seen[ip]; exists {
			continue
		}
		seen[ip] = struct{}{}
		answer.IP = ip
		out = append(out, answer)
	}
	return out
}

func isTrustedWhiteDomainAnswer(ip netip.Addr) bool {
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return false
	}
	for _, prefix := range blockedWhiteDomainAnswerPrefixes {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func formatWhiteDomainDNSAnswers(answers []accWhiteDomainDNSAnswer) string {
	parts := make([]string, 0, len(answers))
	for _, answer := range answers {
		parts = append(parts, answer.IP.Unmap().String())
	}
	return strings.Join(parts, ",")
}

func (s *supervisor) writeACCWhiteDomainIPPoolSnapshot(state accWhiteDomainPoolState) {
	if s == nil {
		return
	}
	s.whiteDomainSnapshotMu.Lock()
	defer s.whiteDomainSnapshotMu.Unlock()
	expectedConnectionGeneration := s.currentConnectionGeneration()
	if state.ConnectionGeneration != expectedConnectionGeneration {
		hostWarnf("discarding stale white-domain snapshot write: code=STALE_WHITE_DNS_GENERATION snapshotConnectionGeneration=%d currentConnectionGeneration=%d poolGeneration=%s", state.ConnectionGeneration, expectedConnectionGeneration, state.PoolGeneration)
		return
	}
	s.mu.Lock()
	coordinator := s.whiteDomainRefreshCoordinator
	s.mu.Unlock()
	if coordinator != nil {
		current, ok := coordinator.snapshotForConnection(time.Now().UTC(), expectedConnectionGeneration)
		if !ok || current.CandidateGeneration != state.CandidateGeneration || current.PoolGeneration != state.PoolGeneration {
			hostWarnf("discarding stale white-domain snapshot content: code=STALE_WHITE_DNS_GENERATION snapshotCandidateGeneration=%s currentCandidateGeneration=%s snapshotPoolGeneration=%s currentPoolGeneration=%s", state.CandidateGeneration, current.CandidateGeneration, state.PoolGeneration, current.PoolGeneration)
			return
		}
	}
	now := time.Now().UTC()
	candidateItems := make([]map[string]any, 0, len(state.Statuses))
	unresolved := make([]map[string]any, 0)
	for _, status := range state.Statuses {
		answers := make([]map[string]any, 0, len(status.Answers))
		for _, answer := range status.Answers {
			answers = append(answers, map[string]any{
				"ip": answer.IP.Unmap().String(), "qtype": answer.QType, "ttlSeconds": answer.TTL,
			})
		}
		item := map[string]any{
			"domain": status.Domain, "proxy": status.Proxy, "whiteDns": append([]string(nil), status.Upstreams...),
			"exitCode": status.ExitCode, "exitSN": status.ExitSN, "generation": status.Generation,
			"answers": answers, "firstSeen": formatOptionalRFC3339(status.FirstSeen),
			"lastSuccess": formatOptionalRFC3339(status.LastSuccess), "expiresAt": formatOptionalRFC3339(status.ExpiresAt),
			"retainUntil": formatOptionalRFC3339(status.RetainUntil), "nextRefreshAt": formatOptionalRFC3339(status.NextRefreshAt),
			"degradedReason": status.DegradedReason,
		}
		candidateItems = append(candidateItems, item)
		if status.DegradedReason != "" {
			unresolved = append(unresolved, map[string]any{
				"domain": status.Domain, "proxy": status.Proxy, "exitCode": status.ExitCode,
				"exitSN": status.ExitSN, "generation": status.Generation, "reason": status.DegradedReason,
			})
		}
	}
	ruleItems := make([]map[string]any, 0, len(state.Rules))
	activeRules := 0
	retainedRules := 0
	for _, rule := range state.Rules {
		ttl := time.Duration(rule.TTLSeconds) * time.Second
		if ttl <= 0 {
			ttl = accWhiteDomainRefreshInterval
		}
		retainWindow := ttl
		if retainWindow < accWhiteDomainRefreshInterval {
			retainWindow = accWhiteDomainRefreshInterval
		}
		firstSeen := rule.FirstSeen
		if firstSeen.IsZero() {
			firstSeen = now
		}
		lastSeen := rule.LastSeen
		if lastSeen.IsZero() {
			lastSeen = now
		}
		expiresAt := rule.ExpiresAt
		if expiresAt.IsZero() {
			expiresAt = lastSeen.Add(ttl)
		}
		retainUntil := rule.RetainUntil
		if retainUntil.IsZero() {
			retainUntil = expiresAt.Add(retainWindow)
		}
		if now.Before(expiresAt) {
			activeRules++
		} else if now.Before(retainUntil) {
			retainedRules++
		}
		nextRefreshAt := rule.NextRefreshAt
		if nextRefreshAt.IsZero() {
			nextRefreshAt = lastSeen.Add(nextACCWhiteDomainRefreshDelay(ttl))
		}
		ruleItems = append(ruleItems, map[string]any{
			"domain": rule.Domain, "proxy": rule.Proxy, "cidr": rule.CIDR,
			"exitCode": rule.ExitCode, "exitSN": rule.ExitSN, "generation": rule.Generation,
			"upstreamUsed": rule.UpstreamUsed, "queryPath": rule.QueryPath,
			"routeExt": rule.RouteExt, "routeLabel": rule.RouteLabel, "nel": rule.NEL,
			"ttlSeconds": rule.TTLSeconds, "degradedReason": rule.DegradedReason,
			"firstSeen": formatOptionalRFC3339(firstSeen), "lastSeen": formatOptionalRFC3339(lastSeen),
			"expiresAt": formatOptionalRFC3339(expiresAt), "retainUntil": formatOptionalRFC3339(retainUntil),
			"nextRefreshAt": formatOptionalRFC3339(nextRefreshAt),
		})
	}
	statusText := "ok"
	if len(state.Candidates) == 0 {
		statusText = "idle"
	} else if state.Degraded {
		statusText = "degraded"
	}
	s.writeJSONSnapshotAtomic(accWhiteDomainPoolSnapshotFile, map[string]any{
		"status":               statusText,
		"readinessSource":      "coordinator-memory-diagnostic",
		"updatedAt":            now.Format(time.RFC3339),
		"connectionGeneration": state.ConnectionGeneration,
		"candidateGeneration":  state.CandidateGeneration,
		"poolGeneration":       state.PoolGeneration,
		"nextRefreshAt":        formatOptionalRFC3339(state.NextRefreshAt),
		"ready":                len(state.Candidates) == 0 || activeRules > 0,
		"degraded":             state.Degraded,
		"degradedReason":       state.DegradedReason,
		"candidateCount":       len(state.Candidates),
		"ruleCount":            len(state.Rules),
		"activeRuleCount":      activeRules,
		"retainedRuleCount":    retainedRules,
		"candidates":           candidateItems,
		"rules":                ruleItems,
		"unresolved":           unresolved,
	})
}

func formatOptionalRFC3339(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func buildACCWhiteDomainCandidates(accCtx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string, bypasses ...controlPlaneBypassTargets) []accWhiteDomainCandidate {
	blocked := directDomainBlockMatcher(runtimeRules, bypasses...)
	seen := map[string]struct{}{}
	out := make([]accWhiteDomainCandidate, 0)
	defaultServers := []string(nil)
	var defaultTarget accExitTarget
	for _, group := range accCtx.Groups {
		servers := readACCGroupWhiteDNSServers(group.Group, resolveFile)
		target, _ := findACCExitTargetByProxy(accCtx.ExitTargets, group.ProxyName)
		if len(defaultServers) == 0 && len(servers) > 0 {
			defaultServers = servers
		}
		if group.IsDefault && len(servers) > 0 {
			defaultServers = servers
			defaultTarget = target
		}
		groupRules := decodeACCGroupPolicyRules(group.Group, resolveFile)
		groupDenies, _, _ := decodeACCGroupDenyPolicyRules(group.Group, resolveFile)
		groupBlocked := directDomainBlockMatcher(mergeRuntimePolicyRules(runtimeRules, groupDenies), bypasses...)
		out = appendACCWhiteDomainCandidates(out, seen, groupRules.ProxyDomains, group.ProxyName, servers, target, groupBlocked)
		out = appendACCWhiteDomainSuffixCandidates(out, seen, groupRules.ProxyDomainSuffixes, group.ProxyName, servers, target, groupBlocked)
		if len(groupRules.ProxyDomainKeywords) > 0 {
			hostWarnf("ACC white-domain real-IP pool cannot pre-resolve keyword domains; proxy=%s keyword=%d", group.ProxyName, len(groupRules.ProxyDomainKeywords))
		}
	}
	defaultExit := strings.TrimSpace(accCtx.DefaultExit)
	if defaultExit == "" {
		defaultExit = defaultProxyGroupName
	}
	if defaultTarget.SN == "" {
		defaultTarget, _ = findDefaultACCExitTarget(accCtx.ExitTargets)
	}
	out = appendACCWhiteDomainCandidates(out, seen, runtimeRules.ProxyDomains, defaultExit, defaultServers, defaultTarget, blocked)
	out = appendACCWhiteDomainSuffixCandidates(out, seen, runtimeRules.ProxyDomainSuffixes, defaultExit, defaultServers, defaultTarget, blocked)
	if len(runtimeRules.ProxyDomainKeywords) > 0 {
		hostWarnf("ACC white-domain real-IP pool cannot pre-resolve runtime keyword domains; keyword=%d", len(runtimeRules.ProxyDomainKeywords))
	}
	return out
}

func appendACCWhiteDomainCandidates(out []accWhiteDomainCandidate, seen map[string]struct{}, domains []string, proxy string, servers []string, target accExitTarget, blocked func(string) bool) []accWhiteDomainCandidate {
	proxy = strings.TrimSpace(proxy)
	if proxy == "" {
		proxy = defaultProxyGroupName
	}
	if len(servers) == 0 {
		return out
	}
	for _, raw := range domains {
		domain := normalizeDomainValue(raw)
		if domain == "" || blocked(domain) {
			continue
		}
		key := proxy + "\x00" + domain
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, accWhiteDomainCandidate{
			Domain: domain, Proxy: proxy, Servers: append([]string{}, servers...),
			ExitCode: target.Code, ExitSN: target.SN, Generation: target.Generation,
		})
	}
	return out
}

func appendACCWhiteDomainSuffixCandidates(out []accWhiteDomainCandidate, seen map[string]struct{}, suffixes []string, proxy string, servers []string, target accExitTarget, blocked func(string) bool) []accWhiteDomainCandidate {
	for _, raw := range suffixes {
		suffix := normalizeDomainValue(raw)
		if suffix == "" {
			continue
		}
		candidates := []string{suffix, "www." + suffix}
		out = appendACCWhiteDomainCandidates(out, seen, candidates, proxy, servers, target, blocked)
	}
	return out
}

func findACCExitTargetByProxy(targets []accExitTarget, proxy string) (accExitTarget, bool) {
	proxy = strings.TrimSpace(proxy)
	for _, target := range targets {
		if target.ProxyName == proxy {
			return target, true
		}
	}
	return accExitTarget{}, false
}

func findDefaultACCExitTarget(targets []accExitTarget) (accExitTarget, bool) {
	for _, target := range targets {
		if target.IsDefault {
			return target, true
		}
	}
	return accExitTarget{}, false
}

func directDomainBlockMatcher(runtimeRules runtimePolicyRules, bypasses ...controlPlaneBypassTargets) func(string) bool {
	runtimeRules = runtimeRules.normalized()
	exact := map[string]struct{}{}
	suffixes := map[string]struct{}{}
	for _, domain := range runtimeRules.DirectDomains {
		if normalized := normalizeDomainValue(domain); normalized != "" {
			exact[normalized] = struct{}{}
		}
	}
	for _, suffix := range runtimeRules.DirectDomainSuffixes {
		if normalized := normalizeDomainValue(suffix); normalized != "" {
			suffixes[normalized] = struct{}{}
		}
	}
	for _, bypass := range bypasses {
		for _, domain := range bypass.Domains {
			if normalized := normalizeDomainValue(domain); normalized != "" {
				exact[normalized] = struct{}{}
			}
		}
	}
	return func(domain string) bool {
		domain = normalizeDomainValue(domain)
		if domain == "" {
			return true
		}
		if _, ok := exact[domain]; ok {
			return true
		}
		for suffix := range suffixes {
			if domain == suffix || strings.HasSuffix(domain, "."+suffix) {
				return true
			}
		}
		return false
	}
}

func appendACCResolvedWhiteDomainPolicyRules(sb *strings.Builder, rules []accResolvedWhiteDomainRule) {
	seen := make(map[string]struct{}, len(rules))
	for _, rule := range rules {
		proxy := strings.TrimSpace(rule.Proxy)
		cidr := strings.TrimSpace(rule.CIDR)
		if proxy == "" || cidr == "" {
			continue
		}
		key := proxy + "\x00" + cidr
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		sb.WriteString(fmt.Sprintf("  - IP-CIDR,%s,%s,no-resolve\n", cidr, proxy))
	}
}

func appendACCResolvedWhiteDomainHosts(sb *strings.Builder, rules []accResolvedWhiteDomainRule) {
	hosts := map[string]map[string]struct{}{}
	for _, rule := range rules {
		domain := normalizeDomainValue(rule.Domain)
		cidr := strings.TrimSpace(rule.CIDR)
		if domain == "" || cidr == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(cidr)
		if err != nil {
			continue
		}
		ip := prefix.Addr().Unmap()
		if !ip.IsValid() {
			continue
		}
		if _, ok := hosts[domain]; !ok {
			hosts[domain] = map[string]struct{}{}
		}
		hosts[domain][ip.String()] = struct{}{}
	}
	if len(hosts) == 0 {
		return
	}
	domains := make([]string, 0, len(hosts))
	for domain := range hosts {
		domains = append(domains, domain)
	}
	sort.Strings(domains)
	sb.WriteString("hosts:\n")
	for _, domain := range domains {
		ips := make([]string, 0, len(hosts[domain]))
		for ip := range hosts[domain] {
			ips = append(ips, ip)
		}
		sort.Strings(ips)
		sb.WriteString(fmt.Sprintf("  %s:\n", domain))
		for _, ip := range ips {
			sb.WriteString(fmt.Sprintf("    - %s\n", ip))
		}
	}
}

func accResolvedWhiteDomainCIDRs(rules []accResolvedWhiteDomainRule) []string {
	out := make([]string, 0, len(rules))
	for _, rule := range rules {
		if cidr := strings.TrimSpace(rule.CIDR); cidr != "" {
			out = append(out, cidr)
		}
	}
	return uniqueStrings(out)
}

func normalizeWhiteDNSServerDialAddress(raw string) (string, bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", false
	}
	if strings.Contains(value, "#") {
		value = strings.TrimSpace(strings.SplitN(value, "#", 2)[0])
	}
	if strings.Contains(value, "://") {
		u, err := url.Parse(value)
		if err != nil {
			return "", false
		}
		value = u.Host
	}
	host, port, err := net.SplitHostPort(value)
	if err == nil {
		if host == "" || port == "" {
			return "", false
		}
		return net.JoinHostPort(host, port), true
	}
	if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
		value = strings.TrimPrefix(strings.TrimSuffix(value, "]"), "[")
	}
	return net.JoinHostPort(value, "53"), true
}

func addrToHostCIDR(addr netip.Addr) (string, bool) {
	if !addr.IsValid() {
		return "", false
	}
	addr = addr.Unmap()
	if addr.Is4() {
		return addr.String() + "/32", true
	}
	if addr.Is6() {
		return addr.String() + "/128", true
	}
	return "", false
}
