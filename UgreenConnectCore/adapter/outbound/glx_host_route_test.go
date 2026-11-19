package outbound

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
)

func TestGLXHostRouteResolverCachesByExplicitExit(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost {
			t.Errorf("method=%s, want POST", r.Method)
		}
		var req glxHostResolveRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		routeLabel := uint32(101)
		nel := "19.13.0"
		if req.ExitCode == "US" {
			routeLabel = 202
			nel = "19.17.0"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{
				"dstIP": req.DstIP, "dstSN": req.ExitSN, "dstNEL": nel,
				"routeExt": 0, "routeLabel": routeLabel,
				"routeLabelSource": "explicit-exit", "exitCode": req.ExitCode,
				"generation": req.Generation,
			},
		})
	}))
	defer server.Close()

	resolver := &glxHostRouteResolver{
		url: server.URL, client: server.Client(), cache: make(map[string]glxHostRouteCacheEntry),
	}
	dst := netip.MustParseAddr("203.0.113.8")
	hkHint := glxRouteHint{ExitCode: "HK", ExitSN: "sn-hk", Generation: 42}
	usHint := glxRouteHint{ExitCode: "US", ExitSN: "sn-us", Generation: 42}

	_, hkLabel, _, hkSN, _, err := resolver.Resolve(context.Background(), dst, hkHint)
	if err != nil {
		t.Fatalf("resolve HK: %v", err)
	}
	_, usLabel, _, usSN, _, err := resolver.Resolve(context.Background(), dst, usHint)
	if err != nil {
		t.Fatalf("resolve US: %v", err)
	}
	if hkLabel != 101 || hkSN != "sn-hk" || usLabel != 202 || usSN != "sn-us" {
		t.Fatalf("unexpected routes hk=%d/%s us=%d/%s", hkLabel, hkSN, usLabel, usSN)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls=%d, want 2", calls.Load())
	}
	if _, _, _, _, _, err := resolver.Resolve(context.Background(), dst, hkHint); err != nil {
		t.Fatalf("cached HK resolve: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("HK cache was not reused, calls=%d", calls.Load())
	}
}

func TestGLXLogicalExitOptionsShareOneSessionIdentity(t *testing.T) {
	sharedGLXConfigRegistry.mu.Lock()
	originalConfigs := sharedGLXConfigRegistry.configs
	originalPending := sharedGLXConfigRegistry.pending
	sharedGLXConfigRegistry.configs = make(map[glxSessionKey]GLXOption)
	sharedGLXConfigRegistry.pending = nil
	sharedGLXConfigRegistry.mu.Unlock()
	defer func() {
		sharedGLXConfigRegistry.mu.Lock()
		sharedGLXConfigRegistry.configs = originalConfigs
		sharedGLXConfigRegistry.pending = originalPending
		sharedGLXConfigRegistry.mu.Unlock()
	}()

	base := GLXOption{Server: "203.0.113.10", Port: 39001, TunnelID: 7, LinkID: 9, PayloadMode: "flow_over_l3"}
	hk := base
	hk.TargetExitCode, hk.TargetExitSN, hk.TargetGeneration = "HK", "hk-sn", 42
	hk.TargetRouteLabel = 19923152
	us := base
	us.TargetExitCode, us.TargetExitSN, us.TargetGeneration = "US", "us-sn", 42
	us.TargetRouteLabel = 19923216

	BeginPendingGLXConfig()
	registerConfiguredGLXOption(hk)
	registerConfiguredGLXOption(us)
	CommitPendingGLXConfig()
	options := configuredGLXOptionsSnapshot()
	if len(options) != 1 {
		t.Fatalf("configured physical GLX sessions = %d, want one", len(options))
	}
	for _, route40 := range []uint64{glxRoute40(0, hk.TargetRouteLabel), glxRoute40(0, us.TargetRouteLabel)} {
		found := false
		for _, target := range options[0].ConfiguredFlowTargets {
			if glxRoute40(target.RouteExt, target.RouteLabel) == route40 {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("merged physical session missing route40=%d", route40)
		}
	}
	keyHK := glxSessionKey{server: hk.Server, port: hk.Port, tunnelID: hk.TunnelID, linkID: hk.LinkID}
	keyUS := glxSessionKey{server: us.Server, port: us.Port, tunnelID: us.TunnelID, linkID: us.LinkID}
	if keyHK != keyUS {
		t.Fatalf("logical exits produced different NC session keys: HK=%+v US=%+v", keyHK, keyUS)
	}
}

func TestGLXSharedSessionAllowsFlowToRawRollback(t *testing.T) {
	session := &glxSession{
		payloadMode:    "flow_over_l3",
		businessRoutes: make(map[uint64]struct{}),
	}
	legacy := &GLXOption{
		PayloadMode: "raw_ip",
		RawIPRoutes: []GLXRawIPRouteOption{{CIDR: "0.0.0.0/0", RouteLabel: 19923216}},
	}
	if err := session.mergeConfiguredOption(legacy); err != nil {
		t.Fatalf("flow-to-raw rollback rejected: %v", err)
	}
	if !session.isBusinessRouteLabel(glxRoute40(0, 19923216)) {
		t.Fatal("rollback route was not merged into shared NC session")
	}
}
