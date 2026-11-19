package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

type protectedCoreDNSRequest struct {
	Domain     string   `json:"domain"`
	QTypes     []string `json:"qtypes"`
	Upstreams  []string `json:"upstreams"`
	Proxy      string   `json:"proxy"`
	ExitCode   string   `json:"exitCode"`
	ExitSN     string   `json:"exitSN"`
	Generation uint64   `json:"generation"`
}

type protectedCoreDNSAnswer struct {
	IP         string `json:"ip"`
	QType      string `json:"qtype"`
	TTLSeconds uint32 `json:"ttlSeconds"`
}

type protectedCoreDNSResponse struct {
	Answers      []protectedCoreDNSAnswer `json:"answers"`
	UpstreamUsed string                   `json:"upstreamUsed"`
	Proxy        string                   `json:"proxy"`
	ExitCode     string                   `json:"exitCode"`
	ExitSN       string                   `json:"exitSN"`
	Generation   uint64                   `json:"generation"`
	RouteExt     uint8                    `json:"routeExt"`
	RouteLabel   uint32                   `json:"routeLabel"`
	NEL          string                   `json:"nel"`
	QueryPath    string                   `json:"queryPath"`
}

type accWhiteDomainDNSAnswer struct {
	IP    netip.Addr
	QType string
	TTL   uint32
}

type accWhiteDomainResolveResult struct {
	Answers      []accWhiteDomainDNSAnswer
	UpstreamUsed string
	Proxy        string
	ExitCode     string
	ExitSN       string
	Generation   uint64
	RouteExt     uint8
	RouteLabel   uint32
	NEL          string
	QueryPath    string
}

func (s *supervisor) resolveACCWhiteDomainViaProtectedCore(ctx context.Context, candidate accWhiteDomainCandidate) (accWhiteDomainResolveResult, error) {
	if s == nil {
		return accWhiteDomainResolveResult{}, fmt.Errorf("supervisor unavailable")
	}
	kind, addr := resolveController(s.cfg)
	client, baseURL, err := controllerHTTPClient(kind, addr, accWhiteDomainResolveTimeout)
	if err != nil {
		return accWhiteDomainResolveResult{}, err
	}
	return queryProtectedCoreDNS(ctx, client, baseURL, s.cfg.secret, candidate, protectedDNSQueryPathForPayloadMode(s.cfg.glxDataPayloadMode))
}

func queryProtectedCoreDNS(ctx context.Context, client *http.Client, baseURL, secret string, candidate accWhiteDomainCandidate, expectedPaths ...string) (accWhiteDomainResolveResult, error) {
	if client == nil {
		return accWhiteDomainResolveResult{}, fmt.Errorf("protected Core DNS HTTP client unavailable")
	}
	upstreams := make([]string, 0, len(candidate.Servers))
	for _, server := range candidate.Servers {
		if upstream, ok := normalizeProtectedDNSUpstream(server); ok {
			upstreams = append(upstreams, upstream)
		}
	}
	upstreams = uniqueStrings(upstreams)
	if len(upstreams) == 0 {
		return accWhiteDomainResolveResult{}, fmt.Errorf("no usable protected whiteDns upstreams")
	}
	reqBody := protectedCoreDNSRequest{
		Domain: candidate.Domain, QTypes: []string{"A", "AAAA"}, Upstreams: upstreams,
		Proxy: candidate.Proxy, ExitCode: candidate.ExitCode, ExitSN: candidate.ExitSN, Generation: candidate.Generation,
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return accWhiteDomainResolveResult{}, err
	}
	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/dns/resolve-protected"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return accWhiteDomainResolveResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(secret) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(secret))
	}
	resp, err := client.Do(req)
	if err != nil {
		return accWhiteDomainResolveResult{}, fmt.Errorf("protected Core DNS request: %w", err)
	}
	defer resp.Body.Close()
	responseBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= http.StatusMultipleChoices {
		return accWhiteDomainResolveResult{}, fmt.Errorf("protected Core DNS status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(responseBody)))
	}
	var response protectedCoreDNSResponse
	if err := json.Unmarshal(responseBody, &response); err != nil {
		return accWhiteDomainResolveResult{}, fmt.Errorf("decode protected Core DNS response: %w", err)
	}
	expectedPath := "core/glx/raw_ip"
	if len(expectedPaths) > 0 && strings.TrimSpace(expectedPaths[0]) != "" {
		expectedPath = strings.TrimSpace(expectedPaths[0])
	}
	if response.QueryPath != expectedPath || response.Proxy != candidate.Proxy || !strings.EqualFold(response.ExitCode, candidate.ExitCode) || response.ExitSN != candidate.ExitSN || response.Generation != candidate.Generation {
		return accWhiteDomainResolveResult{}, fmt.Errorf("protected Core DNS exit evidence mismatch: proxy=%s exit=%s/%s generation=%d path=%s", response.Proxy, response.ExitCode, response.ExitSN, response.Generation, response.QueryPath)
	}
	if response.RouteExt == 0 && response.RouteLabel == 0 {
		return accWhiteDomainResolveResult{}, fmt.Errorf("protected Core DNS returned empty route label")
	}
	normalizedUsed, ok := normalizeProtectedDNSUpstream(response.UpstreamUsed)
	if !ok || !containsString(upstreams, normalizedUsed) {
		return accWhiteDomainResolveResult{}, fmt.Errorf("protected Core DNS used unexpected upstream %q", response.UpstreamUsed)
	}

	result := accWhiteDomainResolveResult{
		UpstreamUsed: normalizedUsed, Proxy: response.Proxy, ExitCode: normalizeExitCode(response.ExitCode),
		ExitSN: response.ExitSN, Generation: response.Generation, RouteExt: response.RouteExt,
		RouteLabel: response.RouteLabel, NEL: response.NEL, QueryPath: response.QueryPath,
	}
	seen := make(map[netip.Addr]struct{}, len(response.Answers))
	for _, answer := range response.Answers {
		ip, err := netip.ParseAddr(strings.TrimSpace(answer.IP))
		if err != nil {
			continue
		}
		ip = ip.Unmap()
		if _, exists := seen[ip]; exists {
			continue
		}
		seen[ip] = struct{}{}
		result.Answers = append(result.Answers, accWhiteDomainDNSAnswer{IP: ip, QType: strings.ToUpper(answer.QType), TTL: answer.TTLSeconds})
	}
	if len(result.Answers) == 0 {
		return accWhiteDomainResolveResult{}, fmt.Errorf("protected Core DNS returned no valid A/AAAA answers")
	}
	return result, nil
}

func protectedDNSQueryPathForPayloadMode(rawMode string) string {
	if strings.EqualFold(strings.TrimSpace(rawMode), "flow_over_l3") {
		return "core/glx/flow_l3"
	}
	return "core/glx/raw_ip"
}

func normalizeProtectedDNSUpstream(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	scheme := "udp"
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", false
		}
		scheme = strings.ToLower(strings.TrimSpace(u.Scheme))
		if scheme != "udp" {
			return "", false
		}
		raw = u.Host
	}
	host, port, err := net.SplitHostPort(raw)
	if err != nil {
		host = strings.Trim(raw, "[]")
		port = "53"
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		return "", false
	}
	if strings.TrimSpace(port) == "" {
		port = "53"
	}
	return scheme + "://" + net.JoinHostPort(addr.String(), port), true
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func minWhiteDomainTTL(result accWhiteDomainResolveResult) time.Duration {
	var min uint32
	for _, answer := range result.Answers {
		if answer.TTL == 0 {
			continue
		}
		if min == 0 || answer.TTL < min {
			min = answer.TTL
		}
	}
	if min == 0 {
		return accWhiteDomainRefreshInterval
	}
	return time.Duration(min) * time.Second
}
