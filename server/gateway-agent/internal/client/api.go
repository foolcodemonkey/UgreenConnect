package client

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"ugreen-connect/gateway-agent/internal/state"
)

type API struct {
	baseURL string
	http    *http.Client
}

func New(baseURL string) *API {
	return &API{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		http:    &http.Client{Timeout: 10 * time.Second},
	}
}

type bizEnvelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type EnrollResp struct {
	Node struct {
		ID   int64  `json:"id"`
		Role string `json:"role"`
	} `json:"node"`
	NodeToken string `json:"nodeToken"`
}

type HeartbeatResp struct {
	ConfigVersion  int64  `json:"configVersion"`
	NeedSync       bool   `json:"needSync"`
	IPDrifted      bool   `json:"ipDrifted"`
	ExpectedExitIP string `json:"expectedExitIp"`
}

func (a *API) Enroll(enrollToken, wgPublicKey, endpoint, reportedExitIP string) (EnrollResp, error) {
	var out EnrollResp
	err := a.doJSON(http.MethodPost, "/api/agent/enroll", "", map[string]any{
		"enrollToken":    enrollToken,
		"wgPublicKey":    wgPublicKey,
		"endpoint":       endpoint,
		"reportedExitIp": reportedExitIP,
	}, &out)
	return out, err
}

func (a *API) Heartbeat(nodeToken string, configVersion int64, reportedExitIP string) (HeartbeatResp, error) {
	var out HeartbeatResp
	err := a.doJSON(http.MethodPost, "/api/agent/heartbeat", nodeToken, map[string]any{
		"configVersion":  configVersion,
		"reportedExitIp": reportedExitIP,
	}, &out)
	return out, err
}

func (a *API) GetConfig(nodeToken string) (state.AgentConfig, error) {
	var out state.AgentConfig
	err := a.doJSON(http.MethodGet, "/api/agent/config", nodeToken, nil, &out)
	return out, err
}

func (a *API) doJSON(method, path, token string, body any, dest any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, a.baseURL+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var env bizEnvelope
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&env); err != nil {
		return fmt.Errorf("http %d decode failed: %w", resp.StatusCode, err)
	}
	if resp.StatusCode >= 400 || env.Code != 0 {
		return fmt.Errorf("http %d code=%d msg=%s", resp.StatusCode, env.Code, env.Message)
	}
	if dest != nil && len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, dest); err != nil {
			return fmt.Errorf("decode data: %w", err)
		}
	}
	return nil
}

// DetectPublicIP queries lightweight IP echo endpoints to detect exit public IP drift.
func DetectPublicIP() string {
	endpoints := []string{
		"https://api.ipify.org",
		"https://ifconfig.me/ip",
		"https://ipv4.icanhazip.com",
	}
	hc := &http.Client{Timeout: 4 * time.Second}
	for _, url := range endpoints {
		resp, err := hc.Get(url)
		if err != nil {
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 128))
		resp.Body.Close()
		ipStr := strings.TrimSpace(string(body))
		if addr, err := netip.ParseAddr(ipStr); err == nil && addr.Is4() {
			return addr.String()
		}
	}
	return ""
}
