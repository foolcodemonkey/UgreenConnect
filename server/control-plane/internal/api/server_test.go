package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"

	"ugreen-connect/control-plane/internal/api"
	"ugreen-connect/control-plane/internal/store"
)

type bizResp struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func newTestServer(t *testing.T) (*httptest.Server, *store.Store) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if _, err := st.BootstrapDefaultTeamAndAdmin("Demo Shop", "pro", "admin", "AdminPass123!"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	ts := httptest.NewServer(api.NewServer(st))
	t.Cleanup(ts.Close)
	return ts, st
}

func doJSON(t *testing.T, ts *httptest.Server, method, path, token string, body any) (*http.Response, bizResp) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req, err := http.NewRequest(method, ts.URL+path, &buf)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var out bizResp
	if method != http.MethodHead {
		_ = json.NewDecoder(resp.Body).Decode(&out)
	}
	return resp, out
}

func TestAuthLifecycleAndRefresh(t *testing.T) {
	ts, _ := newTestServer(t)

	// Health check
	resp, out := doJSON(t, ts, http.MethodGet, "/health", "", nil)
	if resp.StatusCode != http.StatusOK || out.Code != 0 {
		t.Fatalf("health failed: status=%d code=%d", resp.StatusCode, out.Code)
	}

	// Login
	resp, out = doJSON(t, ts, http.MethodPost, "/api/login", "", map[string]any{
		"username": "admin",
		"password": "AdminPass123!",
		"platform": "windows",
	})
	if resp.StatusCode != http.StatusOK || out.Code != 0 {
		t.Fatalf("login failed: %+v", out)
	}
	var tokens store.IssuedTokens
	if err := json.Unmarshal(out.Data, &tokens); err != nil || tokens.AccessToken == "" || tokens.RefreshToken == "" {
		t.Fatalf("invalid tokens: %s", string(out.Data))
	}

	// Heartbeat HEAD
	resp, _ = doJSON(t, ts, http.MethodHead, "/api/heartbeat", tokens.AccessToken, nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("code") != "0" {
		t.Fatalf("heartbeat failed: status=%d code=%s", resp.StatusCode, resp.Header.Get("code"))
	}

	// Account info
	resp, out = doJSON(t, ts, http.MethodGet, "/api/account", tokens.AccessToken, nil)
	if resp.StatusCode != http.StatusOK || out.Code != 0 {
		t.Fatalf("account failed: %+v", out)
	}

	// Refresh token
	resp, out = doJSON(t, ts, http.MethodPost, "/api/token/refresh", "", map[string]any{
		"refreshToken": tokens.RefreshToken,
	})
	if resp.StatusCode != http.StatusOK || out.Code != 0 {
		t.Fatalf("refresh failed: %+v", out)
	}
	var refreshed store.IssuedTokens
	_ = json.Unmarshal(out.Data, &refreshed)
	if refreshed.AccessToken == "" || refreshed.AccessToken == tokens.AccessToken {
		t.Fatalf("expected rotated access token")
	}

	// Change password revokes sessions
	resp, out = doJSON(t, ts, http.MethodPost, "/api/password", refreshed.AccessToken, map[string]any{
		"oldPassword":     "AdminPass123!",
		"newPassword":     "NewPass456!",
		"confirmPassword": "NewPass456!",
	})
	if resp.StatusCode != http.StatusOK || out.Code != 0 {
		t.Fatalf("change password failed: %+v", out)
	}
	resp, _ = doJSON(t, ts, http.MethodHead, "/api/heartbeat", refreshed.AccessToken, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 after password change, got %d", resp.StatusCode)
	}
}

func TestAdminNodesExitsAndKickUser(t *testing.T) {
	ts, _ := newTestServer(t)

	// Admin login
	_, out := doJSON(t, ts, http.MethodPost, "/api/login", "", map[string]any{
		"username": "admin",
		"password": "AdminPass123!",
	})
	var adminTokens store.IssuedTokens
	_ = json.Unmarshal(out.Data, &adminTokens)

	// Create NC node & Exit node
	_, out = doJSON(t, ts, http.MethodPost, "/api/admin/nodes", adminTokens.AccessToken, map[string]any{
		"name":         "cn-sz-nc-1",
		"role":         "nc",
		"endpoint":     "1.2.3.4:51820",
		"wgListenPort": 51820,
	})
	if out.Code != 0 {
		t.Fatalf("create nc failed: %+v", out)
	}
	var ncResp store.CreatedNode
	_ = json.Unmarshal(out.Data, &ncResp)
	if ncResp.EnrollToken == "" || ncResp.Node.ID == 0 {
		t.Fatalf("expected enroll token and node id: %+v", ncResp)
	}

	_, out = doJSON(t, ts, http.MethodPost, "/api/admin/nodes", adminTokens.AccessToken, map[string]any{
		"name":           "us-exit-1",
		"role":           "exit",
		"endpoint":       "43.166.168.114:51820",
		"expectedExitIp": "43.166.168.114",
	})
	if out.Code != 0 {
		t.Fatalf("create exit node failed: %+v", out)
	}
	var exitNodeResp store.CreatedNode
	_ = json.Unmarshal(out.Data, &exitNodeResp)

	// Create Exit mapping (auto subnet 10.100.1.0/24)
	_, out = doJSON(t, ts, http.MethodPost, "/api/admin/exits", adminTokens.AccessToken, map[string]any{
		"name":           "美国1号店",
		"ncNodeId":       ncResp.Node.ID,
		"exitNodeId":     exitNodeResp.Node.ID,
		"guaranteedMbps": 10,
	})
	if out.Code != 0 {
		t.Fatalf("create exit failed: %+v", out)
	}
	var exit store.Exit
	_ = json.Unmarshal(out.Data, &exit)
	if exit.SubnetCIDR != "10.100.1.0/24" {
		t.Fatalf("expected auto subnet 10.100.1.0/24, got %s", exit.SubnetCIDR)
	}

	// Create member user
	_, out = doJSON(t, ts, http.MethodPost, "/api/admin/users", adminTokens.AccessToken, map[string]any{
		"username":           "op1",
		"password":           "OpPass123!",
		"displayName":        "运营小王",
		"role":               "member",
		"department":         "美区运营部",
		"bandwidthLimitMbps": 5,
	})
	if out.Code != 0 {
		t.Fatalf("create user failed: %+v", out)
	}
	var member store.User
	_ = json.Unmarshal(out.Data, &member)

	// Grant exit to member
	_, out = doJSON(t, ts, http.MethodPost, "/api/admin/users/"+strconv.FormatInt(member.ID, 10)+"/exits", adminTokens.AccessToken, map[string]any{
		"exitId": exit.ID,
	})
	if out.Code != 0 {
		t.Fatalf("grant user exit failed: %+v", out)
	}

	// Member login and verify cannot access admin API
	_, out = doJSON(t, ts, http.MethodPost, "/api/login", "", map[string]any{
		"username": "op1",
		"password": "OpPass123!",
	})
	var memberTokens store.IssuedTokens
	_ = json.Unmarshal(out.Data, &memberTokens)

	resp, _ := doJSON(t, ts, http.MethodGet, "/api/admin/users", memberTokens.AccessToken, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for member on admin endpoint, got %d", resp.StatusCode)
	}

	// Admin kicks member
	_, out = doJSON(t, ts, http.MethodPost, "/api/admin/users/"+strconv.FormatInt(member.ID, 10)+"/kick", adminTokens.AccessToken, map[string]any{
		"reason": "resigned",
	})
	if out.Code != 0 {
		t.Fatalf("kick failed: %+v", out)
	}

	// Kicked member immediately gets 401 on heartbeat and cannot re-login
	resp, _ = doJSON(t, ts, http.MethodHead, "/api/heartbeat", memberTokens.AccessToken, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for kicked user heartbeat, got %d", resp.StatusCode)
	}
	_, out = doJSON(t, ts, http.MethodPost, "/api/login", "", map[string]any{
		"username": "op1",
		"password": "OpPass123!",
	})
	if out.Code != 403 {
		t.Fatalf("expected code 403 for disabled user login, got %+v", out)
	}

	// Verify NC config_version bumped and audit log recorded
	_, out = doJSON(t, ts, http.MethodGet, "/api/admin/nodes", adminTokens.AccessToken, nil)
	var nodes []store.Node
	_ = json.Unmarshal(out.Data, &nodes)
	if len(nodes) < 1 || nodes[0].ConfigVersion < 3 {
		t.Fatalf("expected NC config_version >= 3 (init 1 + exit 1 + kick 1), got %+v", nodes)
	}

	_, out = doJSON(t, ts, http.MethodGet, "/api/admin/audit-logs", adminTokens.AccessToken, nil)
	var logs []store.AuditLog
	_ = json.Unmarshal(out.Data, &logs)
	foundKick := false
	for _, l := range logs {
		if l.Action == "kick_user" && l.UserID == member.ID {
			foundKick = true
		}
	}
	if !foundKick {
		t.Fatalf("expected kick_user audit log, got %+v", logs)
	}
}
