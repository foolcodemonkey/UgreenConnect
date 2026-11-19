package route

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	coreDNS "github.com/metacubex/mihomo/dns"

	"github.com/metacubex/http"
	"github.com/metacubex/http/httptest"
)

func TestResolveProtectedDNSReturnsUpstreamExitAndRouteEvidence(t *testing.T) {
	originalExchange := exchangeProtectedDNS
	originalEvidence := lookupProtectedRouteEvidence
	t.Cleanup(func() {
		exchangeProtectedDNS = originalExchange
		lookupProtectedRouteEvidence = originalEvidence
	})

	exchangeProtectedDNS = func(_ context.Context, domain string, qtypes []string, upstream, proxy string) ([]coreDNS.ProtectedAnswer, error) {
		if domain != "www.google.com" || upstream != "udp://47.251.184.18:53" || proxy != "PROXY_US" {
			t.Fatalf("unexpected protected query domain=%q upstream=%q proxy=%q", domain, upstream, proxy)
		}
		return []coreDNS.ProtectedAnswer{{IP: "142.251.150.119", QType: "A", TTLSeconds: 300}}, nil
	}
	lookupProtectedRouteEvidence = func(exitSN string, generation uint64) (protectedRouteEvidence, bool) {
		if exitSN != "sn-us" || generation != 42 {
			t.Fatalf("unexpected evidence key sn=%q generation=%d", exitSN, generation)
		}
		return protectedRouteEvidence{
			ExitCode: "US", ExitSN: "sn-us", Generation: 42,
			RouteExt: 0, RouteLabel: 19923216, NEL: "19.17.0", UpdatedAt: time.Now(),
		}, true
	}

	body := `{"domain":"www.google.com","qtypes":["A","AAAA"],"upstreams":["udp://47.251.184.18:53"],"proxy":"PROXY_US","exitCode":"US","exitSN":"sn-us","generation":42}`
	req := httptest.NewRequest(http.MethodPost, "/resolve-protected", strings.NewReader(body))
	resp := httptest.NewRecorder()
	resolveProtectedDNS(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.Code, resp.Body.String())
	}
	var got protectedDNSResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.QueryPath != "core/glx/raw_ip" || got.UpstreamUsed != "udp://47.251.184.18:53" || got.RouteLabel != 19923216 {
		t.Fatalf("missing protected evidence: %+v", got)
	}
	if len(got.Answers) != 1 || got.Answers[0].TTLSeconds != 300 {
		t.Fatalf("unexpected answers: %+v", got.Answers)
	}
}

func TestResolveProtectedDNSRejectsMismatchedRouteEvidence(t *testing.T) {
	originalExchange := exchangeProtectedDNS
	originalEvidence := lookupProtectedRouteEvidence
	t.Cleanup(func() {
		exchangeProtectedDNS = originalExchange
		lookupProtectedRouteEvidence = originalEvidence
	})
	exchangeProtectedDNS = func(context.Context, string, []string, string, string) ([]coreDNS.ProtectedAnswer, error) {
		return []coreDNS.ProtectedAnswer{{IP: "142.251.150.119", QType: "A", TTLSeconds: 300}}, nil
	}
	lookupProtectedRouteEvidence = func(string, uint64) (protectedRouteEvidence, bool) {
		return protectedRouteEvidence{
			ExitCode: "HK", ExitSN: "sn-hk", Generation: 42,
			RouteLabel: 99, UpdatedAt: time.Now(),
		}, true
	}

	req := httptest.NewRequest(http.MethodPost, "/resolve-protected", strings.NewReader(
		`{"domain":"www.google.com","qtypes":["A"],"upstreams":["udp://47.251.184.18:53"],"proxy":"PROXY_US","exitCode":"US","exitSN":"sn-us","generation":42}`,
	))
	resp := httptest.NewRecorder()
	resolveProtectedDNS(resp, req)
	if resp.Code != http.StatusBadGateway {
		t.Fatalf("status=%d body=%s, want fail-closed evidence rejection", resp.Code, resp.Body.String())
	}
}

func TestResolveProtectedDNSReportsFlowL3FromPinnedRouteEvidence(t *testing.T) {
	originalExchange := exchangeProtectedDNS
	originalEvidence := lookupProtectedRouteEvidence
	t.Cleanup(func() {
		exchangeProtectedDNS = originalExchange
		lookupProtectedRouteEvidence = originalEvidence
	})
	exchangeProtectedDNS = func(context.Context, string, []string, string, string) ([]coreDNS.ProtectedAnswer, error) {
		return []coreDNS.ProtectedAnswer{{IP: "142.251.150.119", QType: "A", TTLSeconds: 300}}, nil
	}
	lookupProtectedRouteEvidence = func(string, uint64) (protectedRouteEvidence, bool) {
		return protectedRouteEvidence{
			ExitCode: "US", ExitSN: "sn-us", Generation: 42, RouteLabel: 19923216,
			Source: "flow-l3-pinned", UpdatedAt: time.Now(),
		}, true
	}

	req := httptest.NewRequest(http.MethodPost, "/resolve-protected", strings.NewReader(
		`{"domain":"www.google.com","qtypes":["A"],"upstreams":["udp://47.251.184.18:53"],"proxy":"PROXY_US","exitCode":"US","exitSN":"sn-us","generation":42}`,
	))
	resp := httptest.NewRecorder()
	resolveProtectedDNS(resp, req)
	if resp.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", resp.Code, resp.Body.String())
	}
	var got protectedDNSResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.QueryPath != "core/glx/flow_l3" {
		t.Fatalf("queryPath=%q, want flow-l3", got.QueryPath)
	}
}
