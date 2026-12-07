package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"

	"ugreen-connect/control-plane/internal/api"
	"ugreen-connect/control-plane/internal/store"
)

func newTestServerWithPlan(t *testing.T, plan string) (*httptest.Server, *store.Store) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "stage2.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.BootstrapDefaultTeamAndAdmin("CrossBorder Demo", plan, "admin", "AdminPass123!"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	ts := httptest.NewServer(api.NewServer(st))
	t.Cleanup(ts.Close)
	return ts, st
}

func TestStage2EndToEndLeasePolicyAndAgentSync(t *testing.T) {
	ts, _ := newTestServerWithPlan(t, "free")

	// 1. Admin login
	_, out := doJSON(t, ts, http.MethodPost, "/api/login", "", map[string]any{
		"username": "admin",
		"password": "AdminPass123!",
		"platform": "windows",
	})
	var adminTokens store.IssuedTokens
	_ = json.Unmarshal(out.Data, &adminTokens)

	// 2. Create NC & Exit nodes + Exit mapping
	_, out = doJSON(t, ts, http.MethodPost, "/api/admin/nodes", adminTokens.AccessToken, map[string]any{
		"name":         "cn-sz-nc-1",
		"role":         "nc",
		"endpoint":     "120.79.1.10:51820",
		"wgListenPort": 51820,
	})
	var ncCreated store.CreatedNode
	_ = json.Unmarshal(out.Data, &ncCreated)

	_, out = doJSON(t, ts, http.MethodPost, "/api/admin/nodes", adminTokens.AccessToken, map[string]any{
		"name":           "us-exit-1",
		"role":           "exit",
		"endpoint":       "43.166.168.114:51820",
		"expectedExitIp": "43.166.168.114",
	})
	var exitCreated store.CreatedNode
	_ = json.Unmarshal(out.Data, &exitCreated)

	_, out = doJSON(t, ts, http.MethodPost, "/api/admin/exits", adminTokens.AccessToken, map[string]any{
		"name":           "美国1号店",
		"ncNodeId":       ncCreated.Node.ID,
		"exitNodeId":     exitCreated.Node.ID,
		"guaranteedMbps": 10,
	})
	var exit store.Exit
	_ = json.Unmarshal(out.Data, &exit)

	// 3. Enroll both NC & Exit agents (one-time enroll token -> long-lived node token)
	_, ncPub, _ := store.GenerateWGKeyPair()
	_, out = doJSON(t, ts, http.MethodPost, "/api/agent/enroll", "", map[string]any{
		"enrollToken": ncCreated.EnrollToken,
		"wgPublicKey": ncPub,
	})
	if out.Code != 0 {
		t.Fatalf("nc enroll failed: %+v", out)
	}
	var ncEnrolled store.EnrollResult
	_ = json.Unmarshal(out.Data, &ncEnrolled)

	// Reusing one-time enroll token must fail with 401
	resp, _ := doJSON(t, ts, http.MethodPost, "/api/agent/enroll", "", map[string]any{
		"enrollToken": ncCreated.EnrollToken,
		"wgPublicKey": ncPub,
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 reusing enroll token, got %d", resp.StatusCode)
	}

	_, exitPub, _ := store.GenerateWGKeyPair()
	_, out = doJSON(t, ts, http.MethodPost, "/api/agent/enroll", "", map[string]any{
		"enrollToken":    exitCreated.EnrollToken,
		"wgPublicKey":    exitPub,
		"reportedExitIp": "43.166.168.114",
	})
	if out.Code != 0 {
		t.Fatalf("exit enroll failed: %+v", out)
	}
	var exitEnrolled store.EnrollResult
	_ = json.Unmarshal(out.Data, &exitEnrolled)

	// 4. Create member op1 and grant exit
	_, out = doJSON(t, ts, http.MethodPost, "/api/admin/users", adminTokens.AccessToken, map[string]any{
		"username":           "op1",
		"password":           "OpPass123!",
		"displayName":        "运营A",
		"role":               "member",
		"bandwidthLimitMbps": 5,
	})
	var op1 store.User
	_ = json.Unmarshal(out.Data, &op1)

	_, out = doJSON(t, ts, http.MethodPost, "/api/admin/users/"+strconv.FormatInt(op1.ID, 10)+"/exits", adminTokens.AccessToken, map[string]any{
		"exitId": exit.ID,
	})
	if out.Code != 0 {
		t.Fatalf("grant exit failed: %+v", out)
	}

	// Member login
	_, out = doJSON(t, ts, http.MethodPost, "/api/login", "", map[string]any{
		"username": "op1",
		"password": "OpPass123!",
		"platform": "windows",
	})
	var op1Tokens store.IssuedTokens
	_ = json.Unmarshal(out.Data, &op1Tokens)

	// 5. GET /api/exits returns authorized exit
	_, out = doJSON(t, ts, http.MethodGet, "/api/exits", op1Tokens.AccessToken, nil)
	var authExits []store.Exit
	_ = json.Unmarshal(out.Data, &authExits)
	if len(authExits) != 1 || authExits[0].ID != exit.ID {
		t.Fatalf("expected 1 authorized exit, got %+v", authExits)
	}

	// 6. Free plan blocks macOS on /api/connect/lease
	resp, out = doJSON(t, ts, http.MethodPost, "/api/connect/lease", op1Tokens.AccessToken, map[string]any{
		"exitId":   exit.ID,
		"platform": "macos",
	})
	if resp.StatusCode != http.StatusForbidden || out.Code != 4031 {
		t.Fatalf("expected 403/4031 for macOS on free plan, got status=%d code=%d", resp.StatusCode, out.Code)
	}

	// 7. Windows lease succeeds and returns platform-agnostic WireGuard contract with whitelist_only & WebRTC STUN block
	resp, out = doJSON(t, ts, http.MethodPost, "/api/connect/lease", op1Tokens.AccessToken, map[string]any{
		"exitId":   exit.ID,
		"platform": "windows",
	})
	if resp.StatusCode != http.StatusOK || out.Code != 0 {
		t.Fatalf("windows lease failed: status=%d out=%+v", resp.StatusCode, out)
	}
	var contract store.ConnectContract
	_ = json.Unmarshal(out.Data, &contract)
	if contract.Primary.MTU != 1280 || contract.Primary.ClientAddress != "10.100.1.2/32" || !contract.Routing.KillSwitch || contract.Primary.ServerPublicKey != ncPub {
		t.Fatalf("unexpected contract: %+v", contract)
	}
	if contract.Routing.Mode != "whitelist_only" || !contract.Routing.BlockWebRTCStun || len(contract.Routing.BusinessPacks) < 2 {
		t.Fatalf("expected compliant whitelist_only + WebRTC STUN protection by default, got %+v", contract.Routing)
	}

	// Verify KYC gate blocks lease when team KYC is pending, then allows after approved
	_, out = doJSON(t, ts, http.MethodPost, "/api/admin/team/kyc", adminTokens.AccessToken, map[string]any{
		"companyName": "深圳跨境科技有限公司",
		"creditCode":  "91440300MA5TEST001",
		"kycStatus":   "pending",
	})
	if out.Code != 0 {
		t.Fatalf("set kyc pending failed: %+v", out)
	}
	resp, out = doJSON(t, ts, http.MethodPost, "/api/connect/lease", op1Tokens.AccessToken, map[string]any{
		"exitId":   exit.ID,
		"platform": "windows",
	})
	if resp.StatusCode != http.StatusForbidden || out.Code != 4033 {
		t.Fatalf("expected 403/4033 when KYC pending, got status=%d code=%d", resp.StatusCode, out.Code)
	}
	_, _ = doJSON(t, ts, http.MethodPost, "/api/admin/team/kyc", adminTokens.AccessToken, map[string]any{
		"kycStatus": "approved",
	})

	// Explicit disconnect writes audit log with clientIp
	resp, out = doJSON(t, ts, http.MethodPost, "/api/connect/disconnect", op1Tokens.AccessToken, map[string]any{
		"exitId": exit.ID,
		"reason": "manual",
	})
	if resp.StatusCode != http.StatusOK || out.Code != 0 {
		t.Fatalf("disconnect audit failed: %+v", out)
	}

	// Re-requesting lease reuses same IP and keypair
	_, out = doJSON(t, ts, http.MethodPost, "/api/connect/lease", op1Tokens.AccessToken, map[string]any{
		"exitId":   exit.ID,
		"platform": "windows",
	})
	var contract2 store.ConnectContract
	_ = json.Unmarshal(out.Data, &contract2)
	if contract2.Primary.ClientAddress != contract.Primary.ClientAddress || contract2.Primary.ClientPublicKey != contract.Primary.ClientPublicKey {
		t.Fatalf("expected lease reuse, got %+v vs %+v", contract2.Primary, contract.Primary)
	}

	// 8. Policy update + versioned incremental fetch
	_, out = doJSON(t, ts, http.MethodPost, "/api/admin/policy", adminTokens.AccessToken, map[string]any{
		"directDomains": []string{"erp.mycompany.cn"},
		"proxyDomains":  []string{"sellercentral.amazon.com"},
		"blockDomains":  []string{"youtube.com"},
	})
	if out.Code != 0 {
		t.Fatalf("update policy failed: %+v", out)
	}
	var pol store.PolicyResponse
	_ = json.Unmarshal(out.Data, &pol)
	if pol.Version != 2 || len(pol.BlockDomains) != 1 {
		t.Fatalf("unexpected policy: %+v", pol)
	}
	// Same version returns changed=false
	_, out = doJSON(t, ts, http.MethodGet, "/api/policy?version=2", op1Tokens.AccessToken, nil)
	var polNoChange store.PolicyResponse
	_ = json.Unmarshal(out.Data, &polNoChange)
	if polNoChange.Changed {
		t.Fatalf("expected changed=false when version matches")
	}

	// 9. NC agent heartbeat sees needSync=true, fetches config with op1 peer & exit route
	_, out = doJSON(t, ts, http.MethodPost, "/api/agent/heartbeat", ncEnrolled.NodeToken, map[string]any{
		"configVersion": 1,
	})
	var hb store.AgentHeartbeatResult
	_ = json.Unmarshal(out.Data, &hb)
	if !hb.NeedSync {
		t.Fatalf("expected nc needSync=true, got %+v", hb)
	}

	_, out = doJSON(t, ts, http.MethodGet, "/api/agent/config", ncEnrolled.NodeToken, nil)
	var ncCfg store.AgentConfig
	_ = json.Unmarshal(out.Data, &ncCfg)
	if len(ncCfg.Peers) != 1 || ncCfg.Peers[0].ClientAddress != "10.100.1.2/32" || ncCfg.Peers[0].BandwidthLimitMbps != 5 {
		t.Fatalf("unexpected nc peers: %+v", ncCfg.Peers)
	}
	if len(ncCfg.Exits) != 1 || ncCfg.Exits[0].ExitPublicKey != exitPub {
		t.Fatalf("unexpected nc exits: %+v", ncCfg.Exits)
	}

	// Exit agent fetches config with NC peer
	_, out = doJSON(t, ts, http.MethodGet, "/api/agent/config", exitEnrolled.NodeToken, nil)
	var exitCfg store.AgentConfig
	_ = json.Unmarshal(out.Data, &exitCfg)
	if len(exitCfg.NCPeers) != 1 || exitCfg.NCPeers[0].NCPublicKey != ncPub {
		t.Fatalf("unexpected exit ncPeers: %+v", exitCfg.NCPeers)
	}

	// 10. Exit IP drift triggers alert and blocks new connect leases (409 / 4091)
	_, out = doJSON(t, ts, http.MethodPost, "/api/agent/heartbeat", exitEnrolled.NodeToken, map[string]any{
		"configVersion":  exitCfg.ConfigVersion,
		"reportedExitIp": "99.88.77.66",
	})
	var exitHB store.AgentHeartbeatResult
	_ = json.Unmarshal(out.Data, &exitHB)
	if !exitHB.IPDrifted {
		t.Fatalf("expected ipDrifted=true")
	}

	resp, out = doJSON(t, ts, http.MethodPost, "/api/connect/lease", op1Tokens.AccessToken, map[string]any{
		"exitId":   exit.ID,
		"platform": "windows",
	})
	if resp.StatusCode != http.StatusConflict || out.Code != 4091 {
		t.Fatalf("expected 409/4091 on drifted exit, got status=%d code=%d", resp.StatusCode, out.Code)
	}

	// 11. Kick op1 removes peer from NC agent config
	_, out = doJSON(t, ts, http.MethodPost, "/api/admin/users/"+strconv.FormatInt(op1.ID, 10)+"/kick", adminTokens.AccessToken, map[string]any{
		"reason": "left",
	})
	if out.Code != 0 {
		t.Fatalf("kick failed: %+v", out)
	}
	_, out = doJSON(t, ts, http.MethodGet, "/api/agent/config", ncEnrolled.NodeToken, nil)
	_ = json.Unmarshal(out.Data, &ncCfg)
	if len(ncCfg.Peers) != 0 {
		t.Fatalf("expected 0 peers on NC after kick, got %+v", ncCfg.Peers)
	}
}
