package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestQueryProtectedCoreDNSCarriesAndValidatesExitEvidence(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/dns/resolve-protected" || r.Method != http.MethodPost {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		var req protectedCoreDNSRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		if req.Domain != "www.google.com" || req.Proxy != "PROXY_US" || req.ExitSN != "sn-us" || req.Generation != 42 {
			t.Fatalf("request lost exit identity: %+v", req)
		}
		_ = json.NewEncoder(w).Encode(protectedCoreDNSResponse{
			Answers:      []protectedCoreDNSAnswer{{IP: "142.251.150.119", QType: "A", TTLSeconds: 300}},
			UpstreamUsed: "udp://47.251.184.18:53", Proxy: "PROXY_US", ExitCode: "US", ExitSN: "sn-us",
			Generation: 42, RouteLabel: 19923216, QueryPath: "core/glx/raw_ip",
		})
	}))
	defer server.Close()

	candidate := accWhiteDomainCandidate{
		Domain: "www.google.com", Proxy: "PROXY_US", Servers: []string{"47.251.184.18"},
		ExitCode: "US", ExitSN: "sn-us", Generation: 42,
	}
	result, err := queryProtectedCoreDNS(context.Background(), server.Client(), server.URL, "secret", candidate)
	if err != nil {
		t.Fatalf("queryProtectedCoreDNS: %v", err)
	}
	if len(result.Answers) != 1 || result.Answers[0].IP.String() != "142.251.150.119" || result.Answers[0].TTL != 300 {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.ExitSN != "sn-us" || result.Generation != 42 || result.QueryPath != "core/glx/raw_ip" {
		t.Fatalf("missing validated evidence: %+v", result)
	}
}

func TestQueryProtectedCoreDNSRejectsMismatchedUpstream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(protectedCoreDNSResponse{
			Answers:      []protectedCoreDNSAnswer{{IP: "142.251.150.119", QType: "A", TTLSeconds: 300}},
			UpstreamUsed: "udp://223.5.5.5:53", Proxy: "PROXY_US", ExitCode: "US", ExitSN: "sn-us",
			Generation: 42, RouteLabel: 19923216, QueryPath: "core/glx/raw_ip",
		})
	}))
	defer server.Close()

	_, err := queryProtectedCoreDNS(context.Background(), server.Client(), server.URL, "", accWhiteDomainCandidate{
		Domain: "www.google.com", Proxy: "PROXY_US", Servers: []string{"47.251.184.18"},
		ExitCode: "US", ExitSN: "sn-us", Generation: 42,
	})
	if err == nil {
		t.Fatal("expected mismatched upstream to be rejected")
	}
}

func TestQueryProtectedCoreDNSAcceptsFlowL3Evidence(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(protectedCoreDNSResponse{
			Answers:      []protectedCoreDNSAnswer{{IP: "142.251.150.119", QType: "A", TTLSeconds: 300}},
			UpstreamUsed: "udp://47.251.184.18:53", Proxy: "PROXY_US", ExitCode: "US", ExitSN: "sn-us",
			Generation: 42, RouteLabel: 19923216, QueryPath: "core/glx/flow_l3",
		})
	}))
	defer server.Close()

	result, err := queryProtectedCoreDNS(context.Background(), server.Client(), server.URL, "", accWhiteDomainCandidate{
		Domain: "www.google.com", Proxy: "PROXY_US", Servers: []string{"47.251.184.18"},
		ExitCode: "US", ExitSN: "sn-us", Generation: 42,
	}, "core/glx/flow_l3")
	if err != nil {
		t.Fatalf("flow-l3 protected DNS evidence rejected: %v", err)
	}
	if result.QueryPath != "core/glx/flow_l3" {
		t.Fatalf("query path = %q", result.QueryPath)
	}
}

func TestNormalizeProtectedDNSUpstreamRejectsTCP(t *testing.T) {
	if _, ok := normalizeProtectedDNSUpstream("tcp://47.251.184.18:53"); ok {
		t.Fatal("TCP whiteDns must fail closed until GLX raw-IP TCP is implemented")
	}
}
