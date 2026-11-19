package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestNewAuthGatewayUsesBusinessHTTPTransport(t *testing.T) {
	cfg := config{
		businessAPIBaseURL: "https://example.com",
		businessAPITimeout: 7 * time.Second,
	}

	gateway := newAuthGateway(cfg, t.TempDir()+"/auth-session.json")

	transport, ok := gateway.client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type = %T, want *http.Transport", gateway.client.Transport)
	}
	if transport.DialContext == nil {
		t.Fatal("transport DialContext is nil, want outbound dialer")
	}
	if transport.Proxy != nil {
		t.Fatal("transport Proxy should be nil for business auth requests")
	}
	if transport.ResponseHeaderTimeout != cfg.businessAPITimeout {
		t.Fatalf("ResponseHeaderTimeout = %s, want %s", transport.ResponseHeaderTimeout, cfg.businessAPITimeout)
	}
}

func TestNewAuthGatewayCapsResponseHeaderTimeout(t *testing.T) {
	cfg := config{
		businessAPIBaseURL: "https://example.com",
		businessAPITimeout: 30 * time.Second,
	}

	gateway := newAuthGateway(cfg, t.TempDir()+"/auth-session.json")
	transport, ok := gateway.client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type = %T, want *http.Transport", gateway.client.Transport)
	}
	if transport.ResponseHeaderTimeout != 10*time.Second {
		t.Fatalf("ResponseHeaderTimeout = %s, want %s", transport.ResponseHeaderTimeout, 10*time.Second)
	}
}

func TestAuthGatewayCaptureTokensTriggersSessionChangedCallback(t *testing.T) {
	path := t.TempDir() + "/auth-session.json"
	gateway := newAuthGateway(config{businessAPIBaseURL: "https://example.com"}, path)
	callbacks := make([]authSessionChange, 0, 1)
	gateway.setSessionChangeCallback(func(change authSessionChange) {
		callbacks = append(callbacks, change)
	})

	body := []byte(`{"code":0,"data":{"accessToken":"access-token","refreshToken":"refresh-token","expireIn":60}}`)
	if err := gateway.captureTokens(body); err != nil {
		t.Fatalf("captureTokens returned error: %v", err)
	}

	if len(callbacks) == 0 || !callbacks[len(callbacks)-1].HasSession {
		t.Fatalf("expected final callback with hasSession=true, got %#v", callbacks)
	}
	if got := strings.TrimSpace(callbacks[len(callbacks)-1].NextFingerprint); got == "" {
		t.Fatalf("expected non-empty session fingerprint after token capture")
	}
	if !gateway.hasValidSession() {
		t.Fatal("expected gateway session to be valid after captureTokens")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected auth session file to be persisted: %v", err)
	}
}

func TestAuthGatewayClearSessionTriggersSessionChangedCallback(t *testing.T) {
	path := t.TempDir() + "/auth-session.json"
	gateway := newAuthGateway(config{businessAPIBaseURL: "https://example.com"}, path)
	gateway.session = authSession{
		AccessToken:  "access-token",
		RefreshToken: "refresh-token",
		ExpireAt:     time.Now().Add(time.Minute),
	}
	if err := os.WriteFile(path, []byte(`{"accessToken":"access-token"}`), 0o600); err != nil {
		t.Fatalf("seed auth session file: %v", err)
	}
	callbacks := make([]authSessionChange, 0, 1)
	gateway.setSessionChangeCallback(func(change authSessionChange) {
		callbacks = append(callbacks, change)
	})

	gateway.clearSession()

	if len(callbacks) == 0 || callbacks[len(callbacks)-1].HasSession {
		t.Fatalf("expected final callback with hasSession=false, got %#v", callbacks)
	}
	if got := strings.TrimSpace(callbacks[len(callbacks)-1].PrevFingerprint); got == "" {
		t.Fatalf("expected previous fingerprint to be reported on clearSession")
	}
	if gateway.hasValidSession() {
		t.Fatal("expected gateway session to be cleared")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected auth session file to be removed, got err=%v", err)
	}
}

func TestAuthGatewayCaptureTokensMarksSessionReplacement(t *testing.T) {
	path := t.TempDir() + "/auth-session.json"
	gateway := newAuthGateway(config{businessAPIBaseURL: "https://example.com"}, path)
	gateway.session = authSession{
		AccessToken:  "old-access-token",
		RefreshToken: "old-refresh-token",
		ExpireAt:     time.Now().Add(time.Minute),
	}

	var got authSessionChange
	gateway.setSessionChangeCallback(func(change authSessionChange) {
		got = change
	})

	body := []byte(`{"code":0,"data":{"accessToken":"new-access-token","refreshToken":"new-refresh-token","expireIn":60}}`)
	if err := gateway.captureTokens(body); err != nil {
		t.Fatalf("captureTokens returned error: %v", err)
	}
	if !got.SessionReplaced {
		t.Fatalf("expected session replacement to be detected, got %#v", got)
	}
	if strings.TrimSpace(got.PrevFingerprint) == "" || strings.TrimSpace(got.NextFingerprint) == "" {
		t.Fatalf("expected replacement fingerprints to be populated, got %#v", got)
	}
	if got.PrevFingerprint == got.NextFingerprint {
		t.Fatalf("expected replacement to change fingerprint, got %#v", got)
	}
}

func TestAuthGatewayHandleHeartbeatPropagatesBusinessFailureAndClearsSession(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead {
			t.Fatalf("method = %s, want HEAD", r.Method)
		}
		if r.URL.Path != "/api/heartbeat" {
			t.Fatalf("path = %s, want /api/heartbeat", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer access-token" {
			t.Fatalf("Authorization = %q, want bearer access token", got)
		}
		w.Header().Set("code", "409")
		w.Header().Set("message", "account logged in elsewhere")
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	gateway := newAuthGateway(config{businessAPIBaseURL: upstream.URL}, t.TempDir()+"/auth-session.json")
	gateway.session = authSession{
		AccessToken:  "access-token",
		RefreshToken: "refresh-token",
		ExpireAt:     time.Now().Add(10 * time.Minute),
	}

	mux := http.NewServeMux()
	gateway.RegisterRoutes(mux)

	req := httptest.NewRequest(http.MethodHead, "/api/heartbeat", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("code"); got != "409" {
		t.Fatalf("code header = %q, want 409", got)
	}
	if got := rec.Header().Get("message"); got != "account logged in elsewhere" {
		t.Fatalf("message header = %q, want upstream message", got)
	}
	if gateway.hasValidSession() {
		t.Fatal("expected heartbeat business failure to clear local session")
	}
}
