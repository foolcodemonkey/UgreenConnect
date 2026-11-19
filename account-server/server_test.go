package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	accounts, err := openStore(filepath.Join(t.TempDir(), "account.json"), "admin", "secret-pass", "exit-1", "serial-1")
	if err != nil {
		t.Fatal(err)
	}
	return httptest.NewServer(newServer(accounts))
}

func TestLoginAndAccount(t *testing.T) {
	server := newTestServer(t)
	defer server.Close()

	bad := postJSON(t, server.URL+"/api/login", `{"username":"admin","password":"nope"}`, "")
	if bad.Code != 1 || bad.Status != http.StatusOK {
		t.Fatalf("bad login status=%d code=%d message=%s", bad.Status, bad.Code, bad.Message)
	}

	good := postJSON(t, server.URL+"/api/login", `{"username":"admin","password":"secret-pass"}`, "")
	if good.Code != 0 || good.Data["accessToken"] == "" {
		t.Fatalf("login code=%d data=%v", good.Code, good.Data)
	}
	token := good.Data["accessToken"].(string)

	account := getJSON(t, server.URL+"/api/account", token)
	if account.Code != 0 || account.Data["accountName"] != "admin" {
		t.Fatalf("account %+v", account)
	}

	heart, err := http.NewRequest(http.MethodHead, server.URL+"/api/heartbeat", nil)
	if err != nil {
		t.Fatal(err)
	}
	heart.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(heart)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("code") != "0" {
		t.Fatalf("heartbeat status=%d code=%s", resp.StatusCode, resp.Header.Get("code"))
	}

	terminal := getJSON(t, server.URL+"/api/terminal?deviceCode=pc-1", "")
	again := getJSON(t, server.URL+"/api/terminal?deviceCode=pc-1", "")
	if terminal.Code != 0 || terminal.DataString == "" || terminal.DataString != again.DataString {
		t.Fatalf("terminal %q %q", terminal.DataString, again.DataString)
	}

	version := getJSON(t, server.URL+"/api/version/UGREEN_CONNECT/WINDOWS", "")
	if version.Data["version"] != "1.0.0" {
		t.Fatalf("version %+v", version.Data)
	}

	reg := postJSON(t, server.URL+"/api/ugreen-connect/register", `{}`, token)
	if reg.Data["serial"] != "serial-1" || reg.Data["deviceType"] != "EDGE" {
		t.Fatalf("register %+v", reg.Data)
	}

	changed := postJSON(t, server.URL+"/api/password", `{"oldPassword":"secret-pass","newPassword":"next-pass","confirmPassword":"next-pass"}`, token)
	if changed.Code != 0 {
		t.Fatalf("password change %+v", changed)
	}
	oldLogin := postJSON(t, server.URL+"/api/login", `{"username":"admin","password":"secret-pass"}`, "")
	if oldLogin.Code == 0 {
		t.Fatal("old password still works")
	}
	next := postJSON(t, server.URL+"/api/login", `{"username":"admin","password":"next-pass"}`, "")
	if next.Code != 0 {
		t.Fatalf("new password login %+v", next)
	}

	refreshed := postJSON(t, server.URL+"/api/token/refresh", `{"refreshToken":"`+next.Data["refreshToken"].(string)+`"}`, "")
	if refreshed.Code != 0 || refreshed.Data["accessToken"] == "" {
		t.Fatalf("refresh %+v", refreshed)
	}
	logout := postJSON(t, server.URL+"/api/logout", `{}`, refreshed.Data["accessToken"].(string))
	if logout.Code != 0 {
		t.Fatalf("logout %+v", logout)
	}
	after := getJSON(t, server.URL+"/api/account", refreshed.Data["accessToken"].(string))
	if after.Status != http.StatusUnauthorized {
		t.Fatalf("account after logout status=%d", after.Status)
	}
}

func TestMissingAdminPassword(t *testing.T) {
	_, err := openStore(filepath.Join(t.TempDir(), "account.json"), "admin", "", "exit-1", "")
	if err == nil || !strings.Contains(err.Error(), "ACCOUNT_ADMIN_PASSWORD") {
		t.Fatalf("err = %v", err)
	}
}

type apiResult struct {
	Status     int
	Code       int
	Message    string
	Data       map[string]any
	DataString string
}

func postJSON(t *testing.T, url, body, token string) apiResult {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return decodeResult(t, resp)
}

func getJSON(t *testing.T, url, token string) apiResult {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return decodeResult(t, resp)
}

func decodeResult(t *testing.T, resp *http.Response) apiResult {
	t.Helper()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	result := apiResult{Status: resp.StatusCode, Code: envelope.Code, Message: envelope.Message, Data: map[string]any{}}
	if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return result
	}
	if err := json.Unmarshal(envelope.Data, &result.DataString); err == nil {
		return result
	}
	if err := json.Unmarshal(envelope.Data, &result.Data); err != nil {
		t.Fatalf("data %s: %v", envelope.Data, err)
	}
	return result
}
