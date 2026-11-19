package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHandlePolicyPackageMessageEmptyPolicyReturnsSuccess(t *testing.T) {
	s := &supervisor{}
	data := map[string]any{
		"content": map[string]any{
			"body": "{}",
		},
	}

	ok, msg := s.handlePolicyPackageMessage(data, "BLACK_WHITE")
	if !ok {
		t.Fatalf("handlePolicyPackageMessage returned failure, msg=%q", msg)
	}
	if msg != "" {
		t.Fatalf("message = %q, want empty to use default confirm ok", msg)
	}
}

func TestHandlePolicyPackageMessageUnchangedPolicyReturnsSuccess(t *testing.T) {
	s := &supervisor{}
	data := map[string]any{
		"content": map[string]any{
			"body": `{"groups":[{"whiteIpData":["10.0.0.1"]}]}`,
		},
	}

	firstOK, firstMsg := s.handlePolicyPackageMessage(data, "IP_GROUP")
	if !firstOK {
		t.Fatalf("first handlePolicyPackageMessage returned failure, msg=%q", firstMsg)
	}
	secondOK, secondMsg := s.handlePolicyPackageMessage(data, "IP_GROUP")
	if !secondOK {
		t.Fatalf("second handlePolicyPackageMessage returned failure, msg=%q", secondMsg)
	}
	if secondMsg != "" {
		t.Fatalf("second message = %q, want empty to use default confirm ok", secondMsg)
	}
}

func TestTrySaveAccJSONFromMessageCachesConnectedMode0PolicyOnlyUpdate(t *testing.T) {
	dir := t.TempDir()
	current := edgeAccConfigUpdate{
		Mode: accModeFullTunnel,
		Groups: []edgeAccGroup{{
			Code:        "US",
			Default:     true,
			ExportList:  []string{"exit-us"},
			WhiteDomain: "white-v1.txt",
			BlackDomain: "black-v1.txt",
		}},
	}
	s := &supervisor{
		cfg:                     config{runtimeDir: dir},
		connState:               "CONNECTED",
		lastAppliedDataPlaneKey: "applied-key",
	}
	s.routeResolver = &routeResolver{
		s:              s,
		accConfig:      current,
		lastGoodRoutes: make(map[string]persistedACCRouteState),
		snNELCache:     make(map[string]snNELCacheEntry),
		accRouteStates: make(map[string]accRouteState),
	}
	update := map[string]any{
		"mode": accModeFullTunnel,
		"groups": []any{map[string]any{
			"code":        "US",
			"default":     true,
			"exportList":  []any{"exit-us"},
			"whiteDomain": "white-v2.txt",
			"blackDomain": "black-v2.txt",
		}},
	}
	next, _, found := extractAccConfigAdvanced(update)
	if !found {
		t.Fatal("test ACC update was not decoded")
	}
	if !shouldCacheMode0PolicyOnlyACCUpdate(s.connState, s.lastAppliedDataPlaneKey, current, next) {
		t.Fatalf("test ACC update is not policy-only: current=%+v next=%+v", current, next)
	}

	saved, reason := s.trySaveAccJSONFromMessage(update, update)
	if !saved || reason != "acc-json-saved-mode-0-policy-only" {
		t.Fatalf("trySaveAccJSONFromMessage saved=%t reason=%q", saved, reason)
	}
	s.mu.Lock()
	timer := s.scheduledDataPlaneTimer
	s.mu.Unlock()
	if timer != nil {
		timer.Stop()
		t.Fatal("Mode 0 policy-only ACC update scheduled a data-plane apply")
	}
	s.routeResolver.accMu.RLock()
	got := s.routeResolver.accConfig
	s.routeResolver.accMu.RUnlock()
	if len(got.Groups) != 1 || got.Groups[0].WhiteDomain != "white-v2.txt" || got.Groups[0].BlackDomain != "black-v2.txt" {
		t.Fatalf("Mode 0 policy-only update was not cached: %+v", got.Groups)
	}
}

func TestHandleBlackWhiteMode0IgnoresLargeLegacyCandidateBundle(t *testing.T) {
	dir := t.TempDir()
	current := edgeAccConfigUpdate{
		Mode: accModeFullTunnel,
		Groups: []edgeAccGroup{{
			Code:       "US",
			Default:    true,
			ExportList: []string{"exit-us"},
		}},
	}
	s := &supervisor{
		cfg:                     config{runtimeDir: dir},
		connState:               "CONNECTED",
		lastAppliedDataPlaneKey: "active-key",
	}
	s.routeResolver = &routeResolver{
		s:              s,
		accConfig:      current,
		lastGoodRoutes: make(map[string]persistedACCRouteState),
		snNELCache:     make(map[string]snNELCacheEntry),
		accRouteStates: make(map[string]accRouteState),
	}
	blackDomains := make([]any, 0, 4745)
	for i := 0; i < cap(blackDomains); i++ {
		blackDomains = append(blackDomains, fmt.Sprintf("candidate-%04d.example", i))
	}
	payload := map[string]any{
		"mode": accModeFullTunnel,
		"groups": []any{map[string]any{
			"code":            "US",
			"default":         true,
			"exportList":      []any{"exit-us"},
			"blackDomain":     "717171-black-domain.txt",
			"blackDomainData": blackDomains,
		}},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	ok, msg := s.handlePolicyPackageMessage(map[string]any{
		"content": map[string]any{"body": string(body)},
	}, "BLACK_WHITE")
	if !ok {
		t.Fatalf("Mode 0 BLACK_WHITE rejected: %s", msg)
	}
	if !s.lastBlackWhiteRules.empty() {
		t.Fatalf("Mode 0 installed business policy rules: %+v", s.lastBlackWhiteRules)
	}
	s.mu.Lock()
	timer := s.scheduledDataPlaneTimer
	s.mu.Unlock()
	if timer != nil {
		timer.Stop()
		t.Fatal("Mode 0 candidate bundle scheduled a Core reload")
	}
}

func TestHandlePolicyPackageMessageFetchFailureReturnsFailure(t *testing.T) {
	s := &supervisor{}

	ok, msg := s.handlePolicyPackageMessage(map[string]any{}, "BLACK_WHITE")
	if ok {
		t.Fatalf("handlePolicyPackageMessage unexpectedly succeeded, msg=%q", msg)
	}
	if !strings.Contains(msg, "pkg") {
		t.Fatalf("message = %q, want package fetch error", msg)
	}
}

func TestFetchBlackWhitePolicyPackagePersistsReferencedGroupFiles(t *testing.T) {
	runtimeDir := t.TempDir()
	manifest := map[string]any{
		"groups": []any{
			map[string]any{
				"code":        "HK",
				"whiteDomain": "71696e6c7832-white-domain.txt",
			},
			map[string]any{
				"code":        "US",
				"default":     true,
				"whiteDomain": "71696e6c78-white-domain.txt",
			},
		},
	}
	configBytes, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	archiveBytes := mustBuildTestTarGz(t, map[string][]byte{
		"bundle/config.json":                        configBytes,
		"bundle/71696e6c7832-white-domain.txt":      []byte("www.baidu.com\n"),
		"nested/71696e6c78-white-domain.txt":        []byte("www.google.com\nwww.state.ny.us\n"),
		"nested/not-referenced-white-domain.txt":    []byte("should-not-be-written.example\n"),
		"nested/71696e6c78-white-domain.txt.backup": []byte("should-not-be-written.example\n"),
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(archiveBytes)
	}))
	defer server.Close()

	s := &supervisor{
		cfg: config{
			runtimeDir: runtimeDir,
		},
		outboundHTTP: server.Client(),
	}
	s.routeResolver = &routeResolver{s: s}

	payload, _, _, err := s.fetchPolicyPayloadFromMessage(map[string]any{
		"pkg": map[string]any{
			"hosts": []any{server.URL},
			"path":  "/policy.tgz",
		},
	}, "BLACK_WHITE")
	if err != nil {
		t.Fatalf("fetch policy payload: %v", err)
	}
	if payload == nil {
		t.Fatal("payload is nil")
	}

	hkPath := filepath.Join(runtimeDir, "conf.d", "71696e6c7832-white-domain.txt")
	usPath := filepath.Join(runtimeDir, "conf.d", "71696e6c78-white-domain.txt")
	if _, err := os.Stat(hkPath); err != nil {
		t.Fatalf("HK white-domain file not persisted: %v", err)
	}
	if _, err := os.Stat(usPath); err != nil {
		t.Fatalf("US white-domain file not persisted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(runtimeDir, "conf.d", "not-referenced-white-domain.txt")); !os.IsNotExist(err) {
		t.Fatalf("unreferenced file stat err = %v, want not exist", err)
	}

	hkRules := decodeACCGroupPolicyRules(edgeAccGroup{Code: "HK", WhiteDomain: "71696e6c7832-white-domain.txt"}, s.resolveACCDataFile)
	usRules := decodeACCGroupPolicyRules(edgeAccGroup{Code: "US", WhiteDomain: "71696e6c78-white-domain.txt"}, s.resolveACCDataFile)
	assertStringSliceContains(t, hkRules.ProxyDomains, "www.baidu.com")
	assertStringSliceContains(t, usRules.ProxyDomains, "www.google.com")
	assertStringSliceContains(t, usRules.ProxyDomains, "www.state.ny.us")
}

func TestConfirmCtrlMessageDefaultsSuccessfulMessageToOK(t *testing.T) {
	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/msg/v1/message/confirm" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"message":"ok"}`))
			return
		}
		defer r.Body.Close()
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"message":"ok"}`))
	}))
	defer server.Close()

	s := &supervisor{
		cfg: config{
			ctrlAPIBaseURL: server.URL,
			ctrlDevice:     "edge",
			ctrlSerial:     "serial-1",
			ctrlSecret:     "secret-1",
		},
		outboundHTTP: server.Client(),
	}

	if _, err := s.confirmCtrlMessage(context.Background(), "uuid-1", "0", ""); err != nil {
		t.Fatalf("confirmCtrlMessage returned error: %v", err)
	}
	if got["uuid"] != "uuid-1" {
		t.Fatalf("uuid = %#v, want %q", got["uuid"], "uuid-1")
	}
	if got["code"] != "0" {
		t.Fatalf("code = %#v, want %q", got["code"], "0")
	}
	if got["message"] != "ok" {
		t.Fatalf("message = %#v, want %q", got["message"], "ok")
	}
	if got["pkgStat"] != true {
		t.Fatalf("pkgStat = %#v, want true", got["pkgStat"])
	}
}

func TestMessagePumpLoopDiscardsPulledMessageAfterSessionReplacement(t *testing.T) {
	requested := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/msg/v1/message/pull" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":null}`))
			return
		}
		select {
		case requested <- struct{}{}:
		default:
		}
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"type":"BLACK_WHITE","uuid":"uuid-1","content":{"body":"{}"}}}`))
	}))
	defer server.Close()

	s := &supervisor{
		cfg: config{
			ctrlAPIBaseURL: server.URL,
			ctrlDevice:     "edge",
			ctrlSerial:     "serial-1",
			ctrlSecret:     "secret-1",
		},
		registeredDevice:  "edge",
		registeredSerial:  "serial-1",
		sessionGeneration: 1,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		s.messagePumpLoop(ctx, 1)
		close(done)
	}()

	select {
	case <-requested:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for message pull request")
	}

	s.advanceSessionGeneration("replacement")
	close(release)

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for stale message pump loop to exit")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.msgPullCount != 1 {
		t.Fatalf("expected stale pulled message to be observed exactly once, got %d", s.msgPullCount)
	}
	if s.msgConfirmCount != 0 {
		t.Fatalf("expected stale pulled message to be discarded before confirm, got %d", s.msgConfirmCount)
	}
}

func TestMessagePumpLoopAppliesPolicyBeforeConfirmCompletes(t *testing.T) {
	confirmSeen := make(chan struct{}, 1)
	releaseConfirm := make(chan struct{})
	secondPull := make(chan struct{}, 1)
	var mu sync.Mutex
	pullCount := 0

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/msg/v1/message/pull":
			mu.Lock()
			pullCount++
			n := pullCount
			mu.Unlock()
			if n == 1 {
				_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"type":"IP_GROUP","uuid":"uuid-ip","content":{"body":"{\"groups\":[{\"whiteIpData\":[\"10.0.0.1\"]}]}"}}}`))
				return
			}
			select {
			case secondPull <- struct{}{}:
			default:
			}
			_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":null}`))
		case "/msg/v1/message/confirm":
			select {
			case confirmSeen <- struct{}{}:
			default:
			}
			<-releaseConfirm
			_, _ = w.Write([]byte(`{"code":0,"message":"ok"}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"message":"ok"}`))
		}
	}))
	defer server.Close()

	s := &supervisor{
		cfg: config{
			ctrlAPIBaseURL: server.URL,
			ctrlDevice:     "edge",
			ctrlSerial:     "serial-1",
			ctrlSecret:     "secret-1",
		},
		outboundHTTP:      server.Client(),
		registeredDevice:  "edge",
		registeredSerial:  "serial-1",
		sessionGeneration: 1,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	deferredCtx, deferredCancel := context.WithCancel(context.Background())
	defer deferredCancel()
	queue := make(chan deferredPulledMessage, deferredMessageQueueSize)
	s.mu.Lock()
	s.msgDeferredQueue = queue
	s.msgDeferredGeneration = 1
	s.mu.Unlock()
	go s.deferredMessageWorker(deferredCtx, 1, queue)

	done := make(chan struct{})
	go func() {
		s.messagePumpLoop(ctx, 1)
		close(done)
	}()

	select {
	case <-confirmSeen:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for confirm request")
	}

	deadline := time.After(3 * time.Second)
	for {
		s.mu.Lock()
		rulesBeforeConfirm := policyRuleCount(s.lastIPGroupRules)
		s.mu.Unlock()
		if rulesBeforeConfirm != 0 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("timed out waiting for IP_GROUP local-first apply before confirm completed")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}

	close(releaseConfirm)
	select {
	case <-secondPull:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for next pull after fast confirm")
	}

	deadline = time.After(3 * time.Second)
	for {
		s.mu.Lock()
		rules := policyRuleCount(s.lastIPGroupRules)
		s.mu.Unlock()
		if rules > 0 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("timed out waiting for deferred IP_GROUP apply")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for message pump loop to exit")
	}
}

func TestMessagePumpLoopAppliesEdgeVNetBeforeConfirm(t *testing.T) {
	confirmSeen := make(chan struct{}, 1)
	var mu sync.Mutex
	pullCount := 0
	var s *supervisor

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/msg/v1/message/pull":
			mu.Lock()
			pullCount++
			n := pullCount
			mu.Unlock()
			if n == 1 {
				_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"type":"EDGE_VNET_IP","uuid":"uuid-vnet","content":{"body":"{\"exportEdge\":[{\"serial\":\"sn-1\",\"code\":\"default\",\"vnetIp\":\"10.0.0.1\",\"exportIp\":[\"10.0.0.0/24\"]}]}"}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":null}`))
		case "/msg/v1/message/confirm":
			if s == nil || s.routeResolver == nil {
				t.Fatal("confirm called before supervisor route resolver was initialized")
			}
			s.routeResolver.vnetMu.RLock()
			exportCount := len(s.routeResolver.vnetConfig.ExportEdge)
			s.routeResolver.vnetMu.RUnlock()
			if exportCount != 1 {
				t.Fatalf("confirm called before EDGE_VNET_IP apply, exportCount=%d", exportCount)
			}
			select {
			case confirmSeen <- struct{}{}:
			default:
			}
			_, _ = w.Write([]byte(`{"code":0,"message":"ok"}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"message":"ok"}`))
		}
	}))
	defer server.Close()

	tempDir := t.TempDir()
	s = &supervisor{
		cfg: config{
			ctrlAPIBaseURL: server.URL,
			ctrlDevice:     "edge",
			ctrlSerial:     "serial-1",
			ctrlSecret:     "secret-1",
			runtimeDir:     tempDir,
			snNELCacheTTL:  time.Minute,
		},
		outboundHTTP:      server.Client(),
		registeredDevice:  "edge",
		registeredSerial:  "serial-1",
		sessionGeneration: 1,
	}
	s.routeResolver = newRouteResolver(s, &testMqttGateway{
		queryNELs: map[string][]string{
			"sn-1": {"19.13.0"},
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		s.messagePumpLoop(ctx, 1)
		close(done)
	}()

	select {
	case <-confirmSeen:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for EDGE_VNET_IP confirm")
	}
	s.routeResolver.vnetMu.RLock()
	exportCount := len(s.routeResolver.vnetConfig.ExportEdge)
	s.routeResolver.vnetMu.RUnlock()
	if exportCount != 1 {
		t.Fatalf("EDGE_VNET_IP should update vnet config before confirm, exportCount=%d", exportCount)
	}
	snapshot := s.ensureRuntimeCacheStore().Snapshot()
	if snapshot.VNetIP == nil {
		t.Fatal("expected EDGE_VNET_IP to persist synchronously")
	}
	if got := len(snapshot.VNetIP.ExportEdge); got != 1 {
		t.Fatalf("persisted EDGE_VNET_IP export count = %d, want 1", got)
	}
	if got := strings.TrimSpace(snapshot.VNetIP.ExportEdge[0].Serial); got != "sn-1" {
		t.Fatalf("persisted EDGE_VNET_IP serial = %q, want sn-1", got)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for message pump loop to exit")
	}
}

func TestDeferredMessageWorkerDropsStaleGeneration(t *testing.T) {
	s := &supervisor{sessionGeneration: 2}
	queue := make(chan deferredPulledMessage, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.deferredMessageWorker(ctx, 1, queue)

	confirmResult := make(chan bool, 1)
	confirmResult <- true
	queue <- deferredPulledMessage{
		uuid:          "uuid-stale",
		msgType:       "IP_GROUP",
		data:          map[string]any{"type": "IP_GROUP", "content": map[string]any{"body": `{"groups":[{"whiteIpData":["10.0.0.1"]}]}`}},
		generation:    1,
		confirmResult: confirmResult,
	}

	time.Sleep(50 * time.Millisecond)
	s.mu.Lock()
	rules := policyRuleCount(s.lastIPGroupRules)
	s.mu.Unlock()
	if rules != 0 {
		t.Fatalf("stale generation message was applied, rules=%d", rules)
	}
}

func TestEnqueueDeferredPulledMessageRejectsFullQueue(t *testing.T) {
	s := &supervisor{
		msgDeferredGeneration: 1,
		msgDeferredQueue:      make(chan deferredPulledMessage, 1),
	}
	s.msgDeferredQueue <- deferredPulledMessage{uuid: "occupied", generation: 1, confirmResult: make(chan bool, 1)}

	err := s.enqueueDeferredPulledMessage(deferredPulledMessage{
		uuid:          "uuid-full",
		msgType:       "IP_GROUP",
		data:          map[string]any{"type": "IP_GROUP"},
		generation:    1,
		confirmResult: make(chan bool, 1),
	})
	if err == nil || !strings.Contains(err.Error(), "queue full") {
		t.Fatalf("enqueue error = %v, want queue full", err)
	}
}

func TestMessagePumpLoopKeepsPolicyApplyWhenConfirmFails(t *testing.T) {
	confirmSeen := make(chan struct{}, 1)
	secondPull := make(chan struct{}, 1)
	var mu sync.Mutex
	pullCount := 0

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/msg/v1/message/pull":
			mu.Lock()
			pullCount++
			n := pullCount
			mu.Unlock()
			if n == 1 {
				_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":{"type":"IP_GROUP","uuid":"uuid-ip","content":{"body":"{\"groups\":[{\"whiteIpData\":[\"10.0.0.1\"]}]}"}}}`))
				return
			}
			select {
			case secondPull <- struct{}{}:
			default:
			}
			_, _ = w.Write([]byte(`{"code":0,"message":"ok","data":null}`))
		case "/msg/v1/message/confirm":
			select {
			case confirmSeen <- struct{}{}:
			default:
			}
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`confirm failed`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"message":"ok"}`))
		}
	}))
	defer server.Close()

	s := &supervisor{
		cfg: config{
			ctrlAPIBaseURL: server.URL,
			ctrlDevice:     "edge",
			ctrlSerial:     "serial-1",
			ctrlSecret:     "secret-1",
		},
		outboundHTTP:      server.Client(),
		registeredDevice:  "edge",
		registeredSerial:  "serial-1",
		sessionGeneration: 1,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		s.messagePumpLoop(ctx, 1)
		close(done)
	}()

	select {
	case <-confirmSeen:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for confirm request")
	}

	s.mu.Lock()
	rules := policyRuleCount(s.lastIPGroupRules)
	s.mu.Unlock()
	if rules == 0 {
		t.Fatal("IP_GROUP policy was not applied before failed confirm")
	}
}

func TestDeferredMessageWorkerDropsNonPolicyAfterConfirmFailure(t *testing.T) {
	s := &supervisor{sessionGeneration: 1}
	queue := make(chan deferredPulledMessage, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.deferredMessageWorker(ctx, 1, queue)

	confirmResult := make(chan bool, 1)
	queue <- deferredPulledMessage{
		uuid:          "uuid-confirm-fail",
		msgType:       "CLIENT_PACKAGE",
		data:          map[string]any{"type": "CLIENT_PACKAGE"},
		generation:    1,
		confirmResult: confirmResult,
	}
	confirmResult <- false

	time.Sleep(50 * time.Millisecond)
	s.mu.Lock()
	rules := policyRuleCount(s.lastIPGroupRules)
	s.mu.Unlock()
	if rules != 0 {
		t.Fatalf("message applied after confirm failure, rules=%d", rules)
	}
}
