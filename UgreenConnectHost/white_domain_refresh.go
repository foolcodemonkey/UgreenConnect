package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"
)

type accWhiteDomainPoolState struct {
	ConnectionGeneration uint64
	CandidateGeneration  string
	PoolGeneration       string
	Candidates           []accWhiteDomainCandidate
	Rules                []accResolvedWhiteDomainRule
	Statuses             []accWhiteDomainCandidateStatus
	NextRefreshAt        time.Time
	Degraded             bool
	DegradedReason       string
}

type accWhiteDomainCandidateStatus struct {
	Domain         string
	Proxy          string
	ExitCode       string
	ExitSN         string
	Generation     uint64
	Upstreams      []string
	Answers        []accWhiteDomainDNSAnswer
	FirstSeen      time.Time
	LastSuccess    time.Time
	ExpiresAt      time.Time
	RetainUntil    time.Time
	NextRefreshAt  time.Time
	DegradedReason string
}

type whiteDomainRefreshEntry struct {
	Candidate      accWhiteDomainCandidate
	Result         accWhiteDomainResolveResult
	FirstSeen      time.Time
	LastSuccess    time.Time
	ExpiresAt      time.Time
	RetainUntil    time.Time
	NextRefreshAt  time.Time
	DegradedReason string
}

type whiteDomainRefreshCall struct {
	done chan struct{}
}

const accWhiteDomainRefreshWorkers = 8

// WhiteDomainRefreshCoordinator owns white-domain DNS deadlines. Its timer is
// intentionally separate from the generic data-plane apply debounce timer.
type WhiteDomainRefreshCoordinator struct {
	mu sync.Mutex

	entries              map[string]*whiteDomainRefreshEntry
	inflight             map[string]*whiteDomainRefreshCall
	epoch                uint64
	epochContext         context.Context
	epochCancel          context.CancelFunc
	connectionGeneration uint64
	candidateGeneration  string
	resolver             accWhiteDomainIPResolver
	isGenerationCurrent  func(uint64) bool
	onStateUpdated       func(accWhiteDomainPoolState)
	onPoolChanged        func() error

	timer           *time.Timer
	timerAt         time.Time
	timerToken      uint64
	applyRetryAt    time.Time
	appliedPoolHash string
}

func newWhiteDomainRefreshCoordinator() *WhiteDomainRefreshCoordinator {
	ctx, cancel := context.WithCancel(context.Background())
	return &WhiteDomainRefreshCoordinator{
		entries:      make(map[string]*whiteDomainRefreshEntry),
		inflight:     make(map[string]*whiteDomainRefreshCall),
		epochContext: ctx,
		epochCancel:  cancel,
	}
}

func nextACCWhiteDomainRefreshDelay(ttl time.Duration) time.Duration {
	if ttl <= 0 {
		return accWhiteDomainRefreshInterval
	}
	delay := ttl * 4 / 5
	if delay < 30*time.Second {
		return 30 * time.Second
	}
	if delay > accWhiteDomainRefreshInterval {
		return accWhiteDomainRefreshInterval
	}
	return delay
}

func (c *WhiteDomainRefreshCoordinator) resolve(
	ctx context.Context,
	connectionGeneration uint64,
	candidates []accWhiteDomainCandidate,
	resolver accWhiteDomainIPResolver,
	isGenerationCurrent func(uint64) bool,
	onStateUpdated func(accWhiteDomainPoolState),
	onPoolChanged func() error,
	seedRules ...[]accResolvedWhiteDomainRule,
) accWhiteDomainPoolState {
	if c == nil {
		return accWhiteDomainPoolState{ConnectionGeneration: connectionGeneration}
	}
	if isGenerationCurrent != nil && !isGenerationCurrent(connectionGeneration) {
		hostInfof("white-domain resolve skipped: code=STALE_WHITE_DNS_GENERATION connectionGeneration=%d", connectionGeneration)
		return c.snapshot(time.Now())
	}
	epoch := c.syncCandidates(connectionGeneration, candidates, resolver, isGenerationCurrent, onStateUpdated, onPoolChanged)
	if len(seedRules) > 0 {
		c.seedRetainedRules(epoch, connectionGeneration, seedRules[0])
	}

	c.resolveCandidates(ctx, epoch, connectionGeneration, candidates, false)

	state := c.snapshot(time.Now())
	c.mu.Lock()
	if c.epoch == epoch && c.connectionGeneration == connectionGeneration {
		c.appliedPoolHash = state.PoolGeneration
		c.applyRetryAt = time.Time{}
		c.scheduleNextLocked(time.Now())
	}
	c.mu.Unlock()
	return state
}

func (c *WhiteDomainRefreshCoordinator) resolveCandidates(ctx context.Context, epoch, connectionGeneration uint64, candidates []accWhiteDomainCandidate, force bool) {
	if len(candidates) == 0 {
		return
	}
	workerCount := min(accWhiteDomainRefreshWorkers, len(candidates))
	jobs := make(chan accWhiteDomainCandidate)
	var wg sync.WaitGroup
	for range workerCount {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for candidate := range jobs {
				c.resolveCandidate(ctx, epoch, connectionGeneration, candidate, force)
			}
		}()
	}
	for _, candidate := range candidates {
		select {
		case jobs <- cloneACCWhiteDomainCandidate(candidate):
		case <-ctx.Done():
			close(jobs)
			wg.Wait()
			return
		}
	}
	close(jobs)
	wg.Wait()
}

func (c *WhiteDomainRefreshCoordinator) seedRetainedRules(epoch, connectionGeneration uint64, rules []accResolvedWhiteDomainRule) {
	if len(rules) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.epoch != epoch || c.connectionGeneration != connectionGeneration {
		return
	}
	grouped := make(map[string][]accResolvedWhiteDomainRule)
	for _, rule := range rules {
		key := strings.Join([]string{
			normalizeDomainValue(rule.Domain), normalizeExitCode(rule.ExitCode), strings.TrimSpace(rule.ExitSN), fmt.Sprint(rule.Generation),
		}, "\x00")
		grouped[key] = append(grouped[key], rule)
	}
	for key, entry := range c.entries {
		if len(entry.Result.Answers) > 0 {
			continue
		}
		retained := grouped[key]
		if len(retained) == 0 {
			continue
		}
		first := retained[0]
		result := accWhiteDomainResolveResult{
			UpstreamUsed: first.UpstreamUsed, Proxy: first.Proxy, ExitCode: first.ExitCode,
			ExitSN: first.ExitSN, Generation: first.Generation, RouteExt: first.RouteExt,
			RouteLabel: first.RouteLabel, NEL: first.NEL, QueryPath: first.QueryPath,
		}
		for _, rule := range retained {
			prefix, err := netip.ParsePrefix(strings.TrimSpace(rule.CIDR))
			if err != nil {
				continue
			}
			qtype := "A"
			if prefix.Addr().Is6() {
				qtype = "AAAA"
			}
			result.Answers = append(result.Answers, accWhiteDomainDNSAnswer{IP: prefix.Addr().Unmap(), QType: qtype, TTL: rule.TTLSeconds})
		}
		if len(result.Answers) == 0 {
			continue
		}
		entry.Result = result
		entry.FirstSeen = first.FirstSeen
		entry.LastSuccess = first.LastSeen
		entry.ExpiresAt = first.ExpiresAt
		entry.RetainUntil = first.RetainUntil
		entry.NextRefreshAt = first.NextRefreshAt
		entry.DegradedReason = first.DegradedReason
		if entry.NextRefreshAt.IsZero() {
			entry.NextRefreshAt = time.Now()
		}
	}
}

func (c *WhiteDomainRefreshCoordinator) syncCandidates(
	connectionGeneration uint64,
	candidates []accWhiteDomainCandidate,
	resolver accWhiteDomainIPResolver,
	isGenerationCurrent func(uint64) bool,
	onStateUpdated func(accWhiteDomainPoolState),
	onPoolChanged func() error,
) uint64 {
	normalized := cloneAndSortACCWhiteDomainCandidates(candidates)
	candidateGeneration := hashACCWhiteDomainCandidates(normalized)

	c.mu.Lock()
	defer c.mu.Unlock()
	c.resolver = resolver
	c.isGenerationCurrent = isGenerationCurrent
	c.onStateUpdated = onStateUpdated
	c.onPoolChanged = onPoolChanged
	if c.connectionGeneration == connectionGeneration && c.candidateGeneration == candidateGeneration {
		return c.epoch
	}

	if c.epochCancel != nil {
		c.epochCancel()
	}
	c.epochContext, c.epochCancel = context.WithCancel(context.Background())
	c.epoch++
	c.connectionGeneration = connectionGeneration
	c.candidateGeneration = candidateGeneration
	c.applyRetryAt = time.Time{}
	c.stopTimerLocked()

	nextEntries := make(map[string]*whiteDomainRefreshEntry, len(normalized))
	for _, candidate := range normalized {
		key := whiteDomainCandidateKey(candidate)
		if current, ok := c.entries[key]; ok && sameACCWhiteDomainCandidate(current.Candidate, candidate) {
			current.Candidate = cloneACCWhiteDomainCandidate(candidate)
			nextEntries[key] = current
			continue
		}
		nextEntries[key] = &whiteDomainRefreshEntry{Candidate: cloneACCWhiteDomainCandidate(candidate)}
	}
	c.entries = nextEntries
	return c.epoch
}

func (c *WhiteDomainRefreshCoordinator) resolveCandidate(ctx context.Context, epoch, connectionGeneration uint64, candidate accWhiteDomainCandidate, force bool) {
	key := whiteDomainCandidateKey(candidate)
	for {
		now := time.Now()
		c.mu.Lock()
		entry, exists := c.entries[key]
		if c.epoch != epoch || c.connectionGeneration != connectionGeneration || !exists || !sameACCWhiteDomainCandidate(entry.Candidate, candidate) {
			c.mu.Unlock()
			return
		}
		if !force && len(entry.Result.Answers) > 0 && now.Before(entry.NextRefreshAt) {
			c.mu.Unlock()
			return
		}
		if call, running := c.inflight[key]; running {
			done := call.done
			c.mu.Unlock()
			select {
			case <-done:
				force = false
				continue
			case <-ctx.Done():
				return
			}
		}
		resolver := c.resolver
		epochContext := c.epochContext
		call := &whiteDomainRefreshCall{done: make(chan struct{})}
		c.inflight[key] = call
		c.mu.Unlock()

		var result accWhiteDomainResolveResult
		var resolveErr error
		if resolver == nil {
			resolveErr = fmt.Errorf("protected white-domain resolver unavailable")
		} else {
			queryCtx, cancel := context.WithTimeout(epochContext, accWhiteDomainResolveTimeout)
			stopParent := context.AfterFunc(ctx, cancel)
			result, resolveErr = resolver(queryCtx, candidate)
			stopParent()
			cancel()
			if resolveErr == nil {
				result.Answers = filterACCWhiteDomainDNSAnswers(result.Answers)
				if len(result.Answers) == 0 {
					resolveErr = fmt.Errorf("protected whiteDns returned no trusted A/AAAA answers")
				}
			}
		}

		c.mu.Lock()
		delete(c.inflight, key)
		entry, current := c.entries[key]
		if c.epoch == epoch && c.connectionGeneration == connectionGeneration && current && sameACCWhiteDomainCandidate(entry.Candidate, candidate) {
			c.updateEntryLocked(entry, result, resolveErr, time.Now())
		}
		close(call.done)
		c.mu.Unlock()
		return
	}
}

func (c *WhiteDomainRefreshCoordinator) updateEntryLocked(entry *whiteDomainRefreshEntry, result accWhiteDomainResolveResult, resolveErr error, now time.Time) {
	if resolveErr != nil {
		entry.DegradedReason = resolveErr.Error()
		entry.NextRefreshAt = now.Add(accWhiteDomainRetryInterval)
		return
	}
	ttl := minWhiteDomainTTL(result)
	if entry.FirstSeen.IsZero() {
		entry.FirstSeen = now
	}
	entry.Result = cloneACCWhiteDomainResolveResult(result)
	entry.LastSuccess = now
	entry.ExpiresAt = now.Add(ttl)
	retainWindow := ttl
	if retainWindow < accWhiteDomainRefreshInterval {
		retainWindow = accWhiteDomainRefreshInterval
	}
	entry.RetainUntil = entry.ExpiresAt.Add(retainWindow)
	entry.NextRefreshAt = now.Add(nextACCWhiteDomainRefreshDelay(ttl))
	entry.DegradedReason = ""
}

func (c *WhiteDomainRefreshCoordinator) refreshDue(epoch, connectionGeneration uint64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.epoch != epoch || c.connectionGeneration != connectionGeneration {
		c.mu.Unlock()
		return
	}
	isCurrent := c.isGenerationCurrent
	c.mu.Unlock()
	if isCurrent != nil && !isCurrent(connectionGeneration) {
		return
	}
	c.mu.Lock()
	if c.epoch != epoch || c.connectionGeneration != connectionGeneration {
		c.mu.Unlock()
		return
	}
	now := time.Now()
	candidates := make([]accWhiteDomainCandidate, 0, len(c.entries))
	for _, entry := range c.entries {
		if entry.NextRefreshAt.IsZero() || !entry.NextRefreshAt.After(now) {
			candidates = append(candidates, cloneACCWhiteDomainCandidate(entry.Candidate))
		}
	}
	c.mu.Unlock()

	c.resolveCandidates(context.Background(), epoch, connectionGeneration, candidates, true)
	_, _ = c.publishRefreshResult(epoch, connectionGeneration)
}

func (c *WhiteDomainRefreshCoordinator) forceRefresh(ctx context.Context, reason string) (accWhiteDomainPoolState, bool, error) {
	if c == nil {
		return accWhiteDomainPoolState{}, false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	epoch := c.epoch
	connectionGeneration := c.connectionGeneration
	isCurrent := c.isGenerationCurrent
	candidates := make([]accWhiteDomainCandidate, 0, len(c.entries))
	for _, entry := range c.entries {
		candidates = append(candidates, cloneACCWhiteDomainCandidate(entry.Candidate))
	}
	if len(candidates) > 0 {
		c.stopTimerLocked()
	}
	c.mu.Unlock()
	if len(candidates) == 0 || (isCurrent != nil && !isCurrent(connectionGeneration)) {
		return c.snapshot(time.Now()), false, nil
	}
	hostInfof("white-domain force refresh started: reason=%s generation=%d candidates=%d", strings.TrimSpace(reason), connectionGeneration, len(candidates))
	c.resolveCandidates(ctx, epoch, connectionGeneration, candidates, true)
	state, applyErr := c.publishRefreshResult(epoch, connectionGeneration)
	hostInfof("white-domain force refresh completed: reason=%s generation=%d rules=%d degraded=%t", strings.TrimSpace(reason), connectionGeneration, len(state.Rules), state.Degraded)
	return state, true, applyErr
}

func (c *WhiteDomainRefreshCoordinator) publishRefreshResult(epoch, connectionGeneration uint64) (accWhiteDomainPoolState, error) {
	state := c.snapshot(time.Now())
	c.mu.Lock()
	if c.epoch != epoch || c.connectionGeneration != connectionGeneration {
		c.mu.Unlock()
		return state, nil
	}
	onStateUpdated := c.onStateUpdated
	onPoolChanged := c.onPoolChanged
	needsApply := state.PoolGeneration != c.appliedPoolHash
	applyDue := c.applyRetryAt.IsZero() || !c.applyRetryAt.After(time.Now())
	if needsApply && applyDue {
		c.applyRetryAt = time.Time{}
	}
	c.scheduleNextLocked(time.Now())
	c.mu.Unlock()

	if onStateUpdated != nil {
		onStateUpdated(state)
	}
	if needsApply && applyDue && onPoolChanged != nil {
		if err := onPoolChanged(); err != nil {
			hostWarnf("white-domain pool apply failed; retry remains independent: generation=%s err=%v", state.PoolGeneration, err)
			c.mu.Lock()
			if c.epoch == epoch && c.connectionGeneration == connectionGeneration {
				c.applyRetryAt = time.Now().Add(accWhiteDomainRetryInterval)
				c.scheduleNextLocked(time.Now())
			}
			c.mu.Unlock()
			return state, err
		}
		c.mu.Lock()
		if c.epoch == epoch && c.connectionGeneration == connectionGeneration {
			c.appliedPoolHash = state.PoolGeneration
			c.applyRetryAt = time.Time{}
			c.scheduleNextLocked(time.Now())
		}
		c.mu.Unlock()
	}
	return state, nil
}

func (c *WhiteDomainRefreshCoordinator) snapshot(now time.Time) accWhiteDomainPoolState {
	if c == nil {
		return accWhiteDomainPoolState{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	state := accWhiteDomainPoolState{
		ConnectionGeneration: c.connectionGeneration,
		CandidateGeneration:  c.candidateGeneration,
	}
	keys := make([]string, 0, len(c.entries))
	for key := range c.entries {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	seenRules := make(map[string]struct{})
	reasons := make([]string, 0)
	for _, key := range keys {
		entry := c.entries[key]
		candidate := cloneACCWhiteDomainCandidate(entry.Candidate)
		state.Candidates = append(state.Candidates, candidate)
		status := accWhiteDomainCandidateStatus{
			Domain: candidate.Domain, Proxy: candidate.Proxy, ExitCode: candidate.ExitCode,
			ExitSN: candidate.ExitSN, Generation: candidate.Generation, Upstreams: append([]string(nil), candidate.Servers...),
			Answers: cloneACCWhiteDomainDNSAnswers(entry.Result.Answers), FirstSeen: entry.FirstSeen,
			LastSuccess: entry.LastSuccess, ExpiresAt: entry.ExpiresAt, RetainUntil: entry.RetainUntil,
			NextRefreshAt: entry.NextRefreshAt, DegradedReason: entry.DegradedReason,
		}
		if !entry.ExpiresAt.IsZero() && !now.Before(entry.ExpiresAt) && now.Before(entry.RetainUntil) {
			status.DegradedReason = firstNonEmpty(status.DegradedReason, "expired_retained")
		}
		if len(entry.Result.Answers) == 0 {
			status.DegradedReason = firstNonEmpty(status.DegradedReason, "unresolved")
		}
		if status.DegradedReason != "" {
			state.Degraded = true
			reasons = append(reasons, candidate.Domain+":"+status.DegradedReason)
		}
		state.Statuses = append(state.Statuses, status)
		if state.NextRefreshAt.IsZero() || (!entry.NextRefreshAt.IsZero() && entry.NextRefreshAt.Before(state.NextRefreshAt)) {
			state.NextRefreshAt = entry.NextRefreshAt
		}
		if len(entry.Result.Answers) == 0 || entry.RetainUntil.IsZero() || !now.Before(entry.RetainUntil) {
			continue
		}
		for _, answer := range entry.Result.Answers {
			cidr, ok := addrToHostCIDR(answer.IP)
			if !ok {
				continue
			}
			ruleKey := candidate.Proxy + "\x00" + candidate.Domain + "\x00" + cidr
			if _, exists := seenRules[ruleKey]; exists {
				continue
			}
			seenRules[ruleKey] = struct{}{}
			state.Rules = append(state.Rules, accResolvedWhiteDomainRule{
				Domain: candidate.Domain, CIDR: cidr, Proxy: candidate.Proxy,
				ExitCode: entry.Result.ExitCode, ExitSN: entry.Result.ExitSN, Generation: entry.Result.Generation,
				UpstreamUsed: entry.Result.UpstreamUsed, QueryPath: entry.Result.QueryPath,
				RouteExt: entry.Result.RouteExt, RouteLabel: entry.Result.RouteLabel, NEL: entry.Result.NEL,
				TTLSeconds: answer.TTL, FirstSeen: entry.FirstSeen, LastSeen: entry.LastSuccess,
				ExpiresAt: entry.ExpiresAt, RetainUntil: entry.RetainUntil, NextRefreshAt: entry.NextRefreshAt,
				DegradedReason: status.DegradedReason,
			})
		}
	}
	sort.SliceStable(state.Rules, func(i, j int) bool {
		if state.Rules[i].Proxy != state.Rules[j].Proxy {
			return state.Rules[i].Proxy < state.Rules[j].Proxy
		}
		if state.Rules[i].Domain != state.Rules[j].Domain {
			return state.Rules[i].Domain < state.Rules[j].Domain
		}
		return state.Rules[i].CIDR < state.Rules[j].CIDR
	})
	state.PoolGeneration = hashACCWhiteDomainRules(state.Rules)
	state.DegradedReason = strings.Join(uniqueStrings(reasons), "; ")
	return state
}

// snapshotForConnection returns one coherent coordinator snapshot. The
// connection generation check belongs here, next to the snapshot lock, so a
// caller cannot accidentally combine a current readiness result with an old
// async refresh result.
func (c *WhiteDomainRefreshCoordinator) snapshotForConnection(now time.Time, expectedConnectionGeneration uint64) (accWhiteDomainPoolState, bool) {
	if c == nil {
		return accWhiteDomainPoolState{}, false
	}
	state := c.snapshot(now)
	if expectedConnectionGeneration != 0 && state.ConnectionGeneration != expectedConnectionGeneration {
		return state, false
	}
	return state, true
}

func (c *WhiteDomainRefreshCoordinator) appliedPoolGeneration() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.appliedPoolHash
}

func (c *WhiteDomainRefreshCoordinator) scheduleNextLocked(now time.Time) {
	if len(c.entries) == 0 {
		c.stopTimerLocked()
		return
	}
	var next time.Time
	for _, entry := range c.entries {
		if entry.NextRefreshAt.IsZero() {
			continue
		}
		if next.IsZero() || entry.NextRefreshAt.Before(next) {
			next = entry.NextRefreshAt
		}
	}
	if !c.applyRetryAt.IsZero() && (next.IsZero() || c.applyRetryAt.Before(next)) {
		next = c.applyRetryAt
	}
	if next.IsZero() {
		next = now.Add(accWhiteDomainRefreshInterval)
	}
	if c.timer != nil && !next.Before(c.timerAt) {
		return
	}
	c.stopTimerLocked()
	delay := time.Until(next)
	if delay < 0 {
		delay = 0
	}
	c.timerToken++
	token := c.timerToken
	epoch := c.epoch
	generation := c.connectionGeneration
	c.timerAt = next
	c.timer = time.AfterFunc(delay, func() {
		c.mu.Lock()
		if c.timerToken != token || c.epoch != epoch || c.connectionGeneration != generation {
			c.mu.Unlock()
			return
		}
		c.timer = nil
		c.timerAt = time.Time{}
		c.mu.Unlock()
		c.refreshDue(epoch, generation)
	})
}

func (c *WhiteDomainRefreshCoordinator) stopTimerLocked() {
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	c.timerAt = time.Time{}
	c.timerToken++
}

func (c *WhiteDomainRefreshCoordinator) stop() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.epochCancel != nil {
		c.epochCancel()
	}
	c.epoch++
	c.stopTimerLocked()
	c.entries = make(map[string]*whiteDomainRefreshEntry)
	c.inflight = make(map[string]*whiteDomainRefreshCall)
	c.mu.Unlock()
}

func (c *WhiteDomainRefreshCoordinator) timerState() (bool, time.Time, uint64) {
	if c == nil {
		return false, time.Time{}, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.timer != nil, c.timerAt, c.connectionGeneration
}

func cloneAndSortACCWhiteDomainCandidates(candidates []accWhiteDomainCandidate) []accWhiteDomainCandidate {
	out := make([]accWhiteDomainCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		out = append(out, cloneACCWhiteDomainCandidate(candidate))
	}
	sort.Slice(out, func(i, j int) bool {
		return whiteDomainCandidateFingerprint(out[i]) < whiteDomainCandidateFingerprint(out[j])
	})
	return out
}

func cloneACCWhiteDomainCandidate(candidate accWhiteDomainCandidate) accWhiteDomainCandidate {
	candidate.Servers = append([]string(nil), candidate.Servers...)
	return candidate
}

func sameACCWhiteDomainCandidate(a, b accWhiteDomainCandidate) bool {
	return whiteDomainCandidateFingerprint(a) == whiteDomainCandidateFingerprint(b)
}

func whiteDomainCandidateKey(candidate accWhiteDomainCandidate) string {
	return strings.Join([]string{
		normalizeDomainValue(candidate.Domain), normalizeExitCode(candidate.ExitCode), strings.TrimSpace(candidate.ExitSN),
		fmt.Sprint(candidate.Generation),
	}, "\x00")
}

func whiteDomainCandidateFingerprint(candidate accWhiteDomainCandidate) string {
	servers := append([]string(nil), candidate.Servers...)
	for i := range servers {
		servers[i] = strings.TrimSpace(servers[i])
	}
	return strings.Join([]string{
		whiteDomainCandidateKey(candidate), strings.TrimSpace(candidate.Proxy), strings.Join(servers, ","),
	}, "\x00")
}

func hashACCWhiteDomainCandidates(candidates []accWhiteDomainCandidate) string {
	parts := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		parts = append(parts, whiteDomainCandidateFingerprint(candidate))
	}
	return hashWhiteDomainParts(parts)
}

func hashACCWhiteDomainRules(rules []accResolvedWhiteDomainRule) string {
	parts := make([]string, 0, len(rules))
	for _, rule := range rules {
		parts = append(parts, strings.Join([]string{rule.Domain, rule.Proxy, rule.CIDR}, "\x00"))
	}
	sort.Strings(parts)
	return hashWhiteDomainParts(parts)
}

func hashWhiteDomainParts(parts []string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:])
}

func cloneACCWhiteDomainResolveResult(result accWhiteDomainResolveResult) accWhiteDomainResolveResult {
	result.Answers = cloneACCWhiteDomainDNSAnswers(result.Answers)
	return result
}

func cloneACCWhiteDomainDNSAnswers(answers []accWhiteDomainDNSAnswer) []accWhiteDomainDNSAnswer {
	return append([]accWhiteDomainDNSAnswer(nil), answers...)
}
