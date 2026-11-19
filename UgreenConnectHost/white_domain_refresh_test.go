package main

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWhiteDomainRefreshDelayUsesDNSResponseTTL(t *testing.T) {
	tests := []struct {
		name string
		ttl  time.Duration
		want time.Duration
	}{
		{name: "missing ttl", want: 5 * time.Minute},
		{name: "minimum clamp", ttl: 10 * time.Second, want: 30 * time.Second},
		{name: "eighty percent", ttl: 60 * time.Second, want: 48 * time.Second},
		{name: "maximum clamp", ttl: 10 * time.Minute, want: 5 * time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := nextACCWhiteDomainRefreshDelay(tt.ttl); got != tt.want {
				t.Fatalf("next refresh delay = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestWhiteDomainRefreshCoordinatorSingleflightsSameCandidate(t *testing.T) {
	coordinator := newWhiteDomainRefreshCoordinator()
	defer coordinator.stop()

	candidate := testWhiteDomainCandidate("www.google.com", "US", "us-sn", 7)
	var calls atomic.Int32
	resolver := func(context.Context, accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
		calls.Add(1)
		time.Sleep(40 * time.Millisecond)
		return testWhiteDomainResult(candidate, "142.251.151.119", 300), nil
	}

	var wg sync.WaitGroup
	states := make(chan accWhiteDomainPoolState, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			states <- coordinator.resolve(context.Background(), 3, []accWhiteDomainCandidate{candidate}, resolver, alwaysCurrentGeneration, nil, nil)
		}()
	}
	wg.Wait()
	close(states)

	if got := calls.Load(); got != 1 {
		t.Fatalf("protected DNS calls = %d, want one singleflight call", got)
	}
	for state := range states {
		if len(state.Rules) != 1 || state.Rules[0].CIDR != "142.251.151.119/32" {
			t.Fatalf("resolved state = %+v", state)
		}
	}
}

func TestWhiteDomainRefreshCoordinatorOnlyAppliesWhenPoolChanges(t *testing.T) {
	coordinator := newWhiteDomainRefreshCoordinator()
	defer coordinator.stop()

	candidate := testWhiteDomainCandidate("www.google.com", "US", "us-sn", 9)
	var answer atomic.Value
	answer.Store("142.251.151.119")
	resolver := func(context.Context, accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
		return testWhiteDomainResult(candidate, answer.Load().(string), 300), nil
	}
	var applies atomic.Int32
	coordinator.resolve(context.Background(), 4, []accWhiteDomainCandidate{candidate}, resolver, alwaysCurrentGeneration, nil, func() error {
		applies.Add(1)
		return nil
	})

	epoch, generation := makeWhiteDomainRefreshDueNow(coordinator)
	coordinator.refreshDue(epoch, generation)
	if got := applies.Load(); got != 0 {
		t.Fatalf("unchanged answers triggered %d applies, want zero", got)
	}

	answer.Store("142.251.151.120")
	epoch, generation = makeWhiteDomainRefreshDueNow(coordinator)
	coordinator.refreshDue(epoch, generation)
	if got := applies.Load(); got != 1 {
		t.Fatalf("changed answers triggered %d applies, want one", got)
	}
}

func TestWhiteDomainRefreshCoordinatorForceRefreshAfterNetworkRecovery(t *testing.T) {
	coordinator := newWhiteDomainRefreshCoordinator()
	defer coordinator.stop()

	candidate := testWhiteDomainCandidate("www.google.com", "US", "us-sn", 10)
	var answer atomic.Value
	answer.Store("142.251.151.119")
	var calls atomic.Int32
	resolver := func(context.Context, accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
		calls.Add(1)
		return testWhiteDomainResult(candidate, answer.Load().(string), 300), nil
	}
	var applies atomic.Int32
	coordinator.resolve(context.Background(), 5, []accWhiteDomainCandidate{candidate}, resolver, alwaysCurrentGeneration, nil, func() error {
		applies.Add(1)
		return nil
	})
	if got := calls.Load(); got != 1 {
		t.Fatalf("initial protected DNS calls=%d want=1", got)
	}

	answer.Store("142.251.151.120")
	state, started, err := coordinator.forceRefresh(context.Background(), "network-recovered")
	if err != nil {
		t.Fatalf("force refresh: %v", err)
	}
	if !started {
		t.Fatal("force refresh was not started")
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("protected DNS calls after force refresh=%d want=2", got)
	}
	if len(state.Rules) != 1 || state.Rules[0].CIDR != "142.251.151.120/32" {
		t.Fatalf("force-refreshed state=%+v", state)
	}
	if got := applies.Load(); got != 1 {
		t.Fatalf("changed force-refresh answers triggered %d applies, want one", got)
	}
}

func TestWhiteDomainRefreshCoordinatorRejectsOldGenerationWriteback(t *testing.T) {
	coordinator := newWhiteDomainRefreshCoordinator()
	defer coordinator.stop()

	oldCandidate := testWhiteDomainCandidate("old.example.com", "HK", "hk-old", 10)
	newCandidate := testWhiteDomainCandidate("new.example.com", "US", "us-new", 11)
	oldStarted := make(chan struct{})
	oldRelease := make(chan struct{})
	resolver := func(ctx context.Context, candidate accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
		if candidate.Generation == oldCandidate.Generation {
			close(oldStarted)
			select {
			case <-oldRelease:
			case <-ctx.Done():
				return accWhiteDomainResolveResult{}, ctx.Err()
			}
			return testWhiteDomainResult(candidate, "8.8.8.8", 300), nil
		}
		return testWhiteDomainResult(candidate, "1.1.1.1", 300), nil
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		coordinator.resolve(context.Background(), 20, []accWhiteDomainCandidate{oldCandidate}, resolver, alwaysCurrentGeneration, nil, nil)
	}()
	<-oldStarted
	state := coordinator.resolve(context.Background(), 21, []accWhiteDomainCandidate{newCandidate}, resolver, alwaysCurrentGeneration, nil, nil)
	close(oldRelease)
	<-done

	if state.ConnectionGeneration != 21 || len(state.Rules) != 1 || state.Rules[0].Domain != newCandidate.Domain {
		t.Fatalf("new generation state = %+v", state)
	}
	current := coordinator.snapshot(time.Now())
	if len(current.Rules) != 1 || current.Rules[0].Domain != newCandidate.Domain {
		t.Fatalf("old generation overwrote current state: %+v", current)
	}
}

func TestACCDataPlaneScheduleDoesNotReplaceWhiteDomainDeadline(t *testing.T) {
	coordinator := newWhiteDomainRefreshCoordinator()
	defer coordinator.stop()
	candidate := testWhiteDomainCandidate("www.google.com", "US", "us-sn", 12)
	resolver := func(context.Context, accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
		return testWhiteDomainResult(candidate, "142.251.151.119", 300), nil
	}
	coordinator.resolve(context.Background(), 30, []accWhiteDomainCandidate{candidate}, resolver, alwaysCurrentGeneration, nil, nil)
	beforeTimer, beforeAt, beforeGeneration := coordinator.timerState()
	if !beforeTimer {
		t.Fatal("white-domain refresh timer was not scheduled")
	}

	s := &supervisor{connectionGeneration: 30}
	s.scheduleDataPlaneApply("acc-push", time.Hour)
	defer func() {
		s.mu.Lock()
		if s.scheduledDataPlaneTimer != nil {
			s.scheduledDataPlaneTimer.Stop()
		}
		s.mu.Unlock()
	}()

	afterTimer, afterAt, afterGeneration := coordinator.timerState()
	if !afterTimer || !afterAt.Equal(beforeAt) || afterGeneration != beforeGeneration {
		t.Fatalf("ACC push changed white-domain deadline: before=%v/%s/%d after=%v/%s/%d", beforeTimer, beforeAt, beforeGeneration, afterTimer, afterAt, afterGeneration)
	}
}

func TestWhiteDomainCoordinatorKeepsDeadlineAcrossTwentyOrdinaryRenders(t *testing.T) {
	coordinator := newWhiteDomainRefreshCoordinator()
	defer coordinator.stop()
	candidate := testWhiteDomainCandidate("www.google.com", "US", "us-sn", 13)
	var calls atomic.Int32
	resolver := func(context.Context, accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
		calls.Add(1)
		return testWhiteDomainResult(candidate, "142.251.151.119", 300), nil
	}
	coordinator.resolve(context.Background(), 40, []accWhiteDomainCandidate{candidate}, resolver, alwaysCurrentGeneration, nil, nil)
	_, firstDeadline, _ := coordinator.timerState()
	for range 20 {
		coordinator.resolve(context.Background(), 40, []accWhiteDomainCandidate{candidate}, resolver, alwaysCurrentGeneration, nil, nil)
	}
	_, finalDeadline, _ := coordinator.timerState()
	if calls.Load() != 1 {
		t.Fatalf("ordinary renders queried protected DNS %d times, want one cached query", calls.Load())
	}
	if !finalDeadline.Equal(firstDeadline) {
		t.Fatalf("ordinary renders moved TTL deadline: first=%s final=%s", firstDeadline, finalDeadline)
	}
}

func TestWhiteDomainReadinessIsNotReadyAfterExpiryDuringRetention(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	payload := map[string]any{
		"candidateCount": 1,
		"ready":          true,
		"rules": []map[string]any{{
			"expiresAt":   now.Add(-time.Second).Format(time.RFC3339),
			"retainUntil": now.Add(time.Minute).Format(time.RFC3339),
		}},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "acc-white-domain-ip-pool.json"), raw, 0o644); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}
	s := &supervisor{cfg: config{runtimeDir: dir}}
	required, ready, reason := s.accWhiteDomainIPPoolReadiness()
	if !required || ready || reason != "expired_retained" {
		t.Fatalf("readiness = required:%t ready:%t reason:%q", required, ready, reason)
	}
}

func TestWhiteDomainReadinessPrefersCurrentCoordinatorOverStaleDiskSnapshot(t *testing.T) {
	dir := t.TempDir()
	s := &supervisor{
		cfg:                  config{runtimeDir: dir},
		connectionGeneration: 42,
	}
	coordinator := newWhiteDomainRefreshCoordinator()
	defer coordinator.stop()
	s.whiteDomainRefreshCoordinator = coordinator
	candidate := testWhiteDomainCandidate("www.google.com", "US", "us-sn", 99)
	state := coordinator.resolve(
		context.Background(), 42, []accWhiteDomainCandidate{candidate},
		func(context.Context, accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
			return testWhiteDomainResult(candidate, "8.8.8.8", 300), nil
		},
		s.isConnectionGenerationCurrent, nil, nil,
	)
	if len(state.Rules) != 1 {
		t.Fatalf("coordinator state rules=%d, want one", len(state.Rules))
	}

	// Simulate the exact production race: the old generation is still present on
	// disk and has already expired, while the coordinator has the new live pool.
	stale := map[string]any{
		"connectionGeneration": uint64(41),
		"candidateCount":       1,
		"rules": []map[string]any{{
			"expiresAt":   time.Now().UTC().Add(-time.Minute).Format(time.RFC3339),
			"retainUntil": time.Now().UTC().Add(-time.Second).Format(time.RFC3339),
		}},
	}
	raw, err := json.Marshal(stale)
	if err != nil {
		t.Fatalf("marshal stale snapshot: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "acc-white-domain-ip-pool.json"), raw, 0o644); err != nil {
		t.Fatalf("write stale snapshot: %v", err)
	}

	required, ready, reason := s.accWhiteDomainIPPoolReadiness()
	if !required || !ready {
		t.Fatalf("readiness used stale disk state: required:%t ready:%t reason:%q", required, ready, reason)
	}
}

func TestWhiteDomainReadinessRejectsCoordinatorFromWrongConnectionGeneration(t *testing.T) {
	s := &supervisor{cfg: config{runtimeDir: t.TempDir()}, connectionGeneration: 42}
	coordinator := newWhiteDomainRefreshCoordinator()
	defer coordinator.stop()
	s.whiteDomainRefreshCoordinator = coordinator
	candidate := testWhiteDomainCandidate("www.google.com", "US", "us-sn", 100)
	coordinator.resolve(
		context.Background(), 41, []accWhiteDomainCandidate{candidate},
		func(context.Context, accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
			return testWhiteDomainResult(candidate, "8.8.8.8", 300), nil
		},
		alwaysCurrentGeneration, nil, nil,
	)

	required, ready, reason := s.accWhiteDomainIPPoolReadiness()
	if !required || ready || !strings.Contains(reason, "connection generation") {
		t.Fatalf("wrong-generation readiness = required:%t ready:%t reason:%q", required, ready, reason)
	}
}

func TestWhiteDomainSnapshotWriteRejectsOldPoolContent(t *testing.T) {
	dir := t.TempDir()
	s := &supervisor{cfg: config{runtimeDir: dir}, connectionGeneration: 42}
	coordinator := newWhiteDomainRefreshCoordinator()
	defer coordinator.stop()
	s.whiteDomainRefreshCoordinator = coordinator
	candidate := testWhiteDomainCandidate("www.google.com", "US", "us-sn", 101)
	current := coordinator.resolve(
		context.Background(), 42, []accWhiteDomainCandidate{candidate},
		func(context.Context, accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
			return testWhiteDomainResult(candidate, "8.8.8.8", 300), nil
		},
		s.isConnectionGenerationCurrent, nil, nil,
	)
	s.writeACCWhiteDomainIPPoolSnapshot(current)
	stale := current
	stale.CandidateGeneration = "old-candidates"
	stale.PoolGeneration = "old-pool"
	s.writeACCWhiteDomainIPPoolSnapshot(stale)

	raw, err := os.ReadFile(filepath.Join(dir, "acc-white-domain-ip-pool.json"))
	if err != nil {
		t.Fatalf("read pool snapshot: %v", err)
	}
	var snapshot struct {
		CandidateGeneration string `json:"candidateGeneration"`
		PoolGeneration      string `json:"poolGeneration"`
	}
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatalf("decode pool snapshot: %v", err)
	}
	if snapshot.CandidateGeneration != current.CandidateGeneration || snapshot.PoolGeneration != current.PoolGeneration {
		t.Fatalf("stale pool content overwrote current snapshot: %+v current=%s/%s", snapshot, current.CandidateGeneration, current.PoolGeneration)
	}
}

func TestWhiteDomainPoolGateIsRelaxedOnlyForFlowOverL3(t *testing.T) {
	tests := []struct {
		name        string
		payloadMode string
		required    bool
		ready       bool
		wantBlock   bool
	}{
		{name: "flow pending is per-group", payloadMode: "flow_over_l3", required: true, ready: false, wantBlock: false},
		{name: "raw pending blocks cold start", payloadMode: "raw_ip", required: true, ready: false, wantBlock: true},
		{name: "ready never blocks", payloadMode: "raw_ip", required: true, ready: true, wantBlock: false},
		{name: "no pool never blocks", payloadMode: "raw_ip", required: false, ready: false, wantBlock: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := whiteDomainPoolBlocksGlobalConnect(tt.payloadMode, tt.required, tt.ready); got != tt.wantBlock {
				t.Fatalf("white-domain gate = %t, want %t", got, tt.wantBlock)
			}
		})
	}
}

func TestWhiteDomainReadinessWakeRequiresRawPendingAndUnchangedPool(t *testing.T) {
	now := time.Now().UTC()
	state := accWhiteDomainPoolState{
		PoolGeneration: "pool-v1",
		Candidates:     []accWhiteDomainCandidate{{Domain: "www.google.com"}},
		Statuses: []accWhiteDomainCandidateStatus{{
			Answers:   []accWhiteDomainDNSAnswer{{IP: netip.MustParseAddr("8.8.8.8"), QType: "A", TTL: 300}},
			ExpiresAt: now.Add(time.Minute),
		}},
	}
	cases := []struct {
		name     string
		mode     string
		state    string
		applied  string
		wantWake bool
	}{
		{name: "raw pending same pool", mode: "raw_ip", state: "WHITE_DNS_REFRESHING", applied: "pool-v1", wantWake: true},
		{name: "flow never reloads for status only", mode: "flow_over_l3", state: "WHITE_DNS_REFRESHING", applied: "pool-v1", wantWake: false},
		{name: "content changed uses normal pool apply", mode: "raw_ip", state: "WHITE_DNS_REFRESHING", applied: "pool-old", wantWake: false},
		{name: "connected does not wake", mode: "raw_ip", state: "CONNECTED", applied: "pool-v1", wantWake: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldWakeRawWhiteDomainReadiness(tc.mode, tc.state, tc.applied, state, now); got != tc.wantWake {
				t.Fatalf("shouldWakeRawWhiteDomainReadiness=%t, want %t", got, tc.wantWake)
			}
		})
	}
}

func TestWhiteDomainPendingErrorDoesNotBecomeCoreConfig(t *testing.T) {
	s := &supervisor{
		cfg:                  config{runtimeDir: t.TempDir()},
		connectionGeneration: 7,
		connectStatusWaitCh:  make(chan struct{}),
	}
	s.setCoreConfigError(&whiteDomainPoolPendingError{
		ConnectionGeneration: 7,
		Reason:               "white-domain dynamic IP pool not ready: refresh pending",
	})
	if s.connState != "WHITE_DNS_REFRESHING" || s.connErrorCode != "WHITE_DNS_NOT_READY" {
		t.Fatalf("pending error state=%s code=%s message=%s", s.connState, s.connErrorCode, s.connError)
	}

	// A completion from the previous connection must not overwrite the current
	// state, even when it reaches the generic error adapter late.
	s.setCoreConfigError(&whiteDomainPoolPendingError{
		ConnectionGeneration: 6,
		Reason:               "old generation",
	})
	if s.connState != "WHITE_DNS_REFRESHING" || s.connErrorCode != "WHITE_DNS_NOT_READY" {
		t.Fatalf("stale pending error overwrote state=%s code=%s", s.connState, s.connErrorCode)
	}
}

func testWhiteDomainCandidate(domain, code, sn string, generation uint64) accWhiteDomainCandidate {
	return accWhiteDomainCandidate{
		Domain: domain, Proxy: "PROXY_" + code, Servers: []string{"47.251.184.18"},
		ExitCode: code, ExitSN: sn, Generation: generation,
	}
}

func testWhiteDomainResult(candidate accWhiteDomainCandidate, ip string, ttl uint32) accWhiteDomainResolveResult {
	return accWhiteDomainResolveResult{
		Answers:      []accWhiteDomainDNSAnswer{{IP: netip.MustParseAddr(ip), QType: "A", TTL: ttl}},
		UpstreamUsed: "udp://47.251.184.18:53", Proxy: candidate.Proxy,
		ExitCode: candidate.ExitCode, ExitSN: candidate.ExitSN, Generation: candidate.Generation,
		RouteExt: 1, RouteLabel: 2, NEL: "22.53.0", QueryPath: "core/glx/raw_ip",
	}
}

func alwaysCurrentGeneration(uint64) bool { return true }

func makeWhiteDomainRefreshDueNow(coordinator *WhiteDomainRefreshCoordinator) (uint64, uint64) {
	coordinator.mu.Lock()
	defer coordinator.mu.Unlock()
	if coordinator.timer != nil {
		coordinator.timer.Stop()
		coordinator.timer = nil
	}
	for _, entry := range coordinator.entries {
		entry.NextRefreshAt = time.Now().Add(-time.Second)
	}
	return coordinator.epoch, coordinator.connectionGeneration
}
