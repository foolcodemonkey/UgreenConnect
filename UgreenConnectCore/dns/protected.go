package dns

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"

	D "github.com/miekg/dns"
)

type ProtectedAnswer struct {
	IP         string `json:"ip"`
	QType      string `json:"qtype"`
	TTLSeconds uint32 `json:"ttlSeconds"`
}

var newProtectedDNSClient = func(address, schema, proxy string) dnsClient {
	return newClient(address, nil, schema, nil, nil, proxy)
}

// ExchangeProtected performs an uncached DNS exchange against one explicit
// upstream through one explicit mihomo proxy group.
func ExchangeProtected(ctx context.Context, domain string, qtypes []string, upstream, proxy string) ([]ProtectedAnswer, error) {
	domain = strings.TrimSpace(strings.TrimSuffix(domain, "."))
	proxy = strings.TrimSpace(proxy)
	if domain == "" || proxy == "" {
		return nil, fmt.Errorf("protected DNS requires domain and proxy")
	}
	schema, address, err := parseProtectedUpstream(upstream)
	if err != nil {
		return nil, err
	}
	client := newProtectedDNSClient(address, schema, proxy)
	if len(qtypes) == 0 {
		qtypes = []string{"A", "AAAA"}
	}

	seen := make(map[string]struct{})
	answers := make([]ProtectedAnswer, 0, 4)
	for _, rawType := range qtypes {
		qtypeName := strings.ToUpper(strings.TrimSpace(rawType))
		qtype, ok := D.StringToType[qtypeName]
		if !ok || (qtype != D.TypeA && qtype != D.TypeAAAA) {
			return nil, fmt.Errorf("unsupported protected DNS qtype %q", rawType)
		}
		query := new(D.Msg)
		query.SetQuestion(D.Fqdn(domain), qtype)
		response, err := client.ExchangeContext(ctx, query)
		if err != nil {
			return nil, fmt.Errorf("protected DNS %s via %s: %w", upstream, proxy, err)
		}
		if response == nil || response.Rcode != D.RcodeSuccess {
			return nil, fmt.Errorf("protected DNS %s returned rcode=%d", upstream, responseRCode(response))
		}
		for _, rr := range response.Answer {
			var ip netip.Addr
			switch answer := rr.(type) {
			case *D.A:
				parsed, valid := netip.AddrFromSlice(answer.A)
				if !valid {
					continue
				}
				ip = parsed.Unmap()
			case *D.AAAA:
				parsed, valid := netip.AddrFromSlice(answer.AAAA)
				if !valid {
					continue
				}
				ip = parsed.Unmap()
			default:
				continue
			}
			key := qtypeName + "|" + ip.String()
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			answers = append(answers, ProtectedAnswer{IP: ip.String(), QType: qtypeName, TTLSeconds: rr.Header().Ttl})
		}
	}
	if len(answers) == 0 {
		return nil, fmt.Errorf("protected DNS %s returned no A/AAAA answers", upstream)
	}
	return answers, nil
}

func parseProtectedUpstream(raw string) (schema string, address string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", fmt.Errorf("empty protected DNS upstream")
	}
	if !strings.Contains(raw, "://") {
		raw = "udp://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", fmt.Errorf("invalid protected DNS upstream: %w", err)
	}
	schema = strings.ToLower(strings.TrimSpace(u.Scheme))
	if schema != "udp" {
		return "", "", fmt.Errorf("unsupported protected DNS scheme %q", schema)
	}
	host := strings.TrimSpace(u.Hostname())
	if _, err := netip.ParseAddr(host); err != nil {
		return "", "", fmt.Errorf("protected DNS upstream must be an IP address: %q", host)
	}
	port := strings.TrimSpace(u.Port())
	if port == "" {
		port = "53"
	}
	return schema, net.JoinHostPort(host, port), nil
}

func responseRCode(msg *D.Msg) int {
	if msg == nil {
		return -1
	}
	return msg.Rcode
}
