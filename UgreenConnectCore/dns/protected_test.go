package dns

import (
	"context"
	"net"
	"sync/atomic"
	"testing"

	D "github.com/miekg/dns"
)

type fakeProtectedDNSClient struct {
	call *atomic.Int32
}

func (c *fakeProtectedDNSClient) ExchangeContext(_ context.Context, query *D.Msg) (*D.Msg, error) {
	call := c.call.Add(1)
	response := new(D.Msg)
	response.SetReply(query)
	ip := net.ParseIP("142.251.151.119")
	if call > 1 {
		ip = net.ParseIP("142.251.151.120")
	}
	response.Answer = []D.RR{&D.A{
		Hdr: D.RR_Header{Name: query.Question[0].Name, Rrtype: D.TypeA, Class: D.ClassINET, Ttl: 123},
		A:   ip,
	}}
	return response, nil
}

func (c *fakeProtectedDNSClient) Address() string  { return "47.251.184.18:53" }
func (c *fakeProtectedDNSClient) ResetConnection() {}

func TestExchangeProtectedDoesNotReuseGeneralOrPreviousDNSAnswer(t *testing.T) {
	original := newProtectedDNSClient
	defer func() { newProtectedDNSClient = original }()

	var exchanges atomic.Int32
	var factories atomic.Int32
	newProtectedDNSClient = func(address, schema, proxy string) dnsClient {
		factories.Add(1)
		if address != "47.251.184.18:53" || schema != "udp" || proxy != "PROXY_US" {
			t.Fatalf("protected DNS client = %s/%s/%s", address, schema, proxy)
		}
		return &fakeProtectedDNSClient{call: &exchanges}
	}

	first, err := ExchangeProtected(context.Background(), "www.google.com", []string{"A"}, "udp://47.251.184.18:53", "PROXY_US")
	if err != nil {
		t.Fatalf("first exchange: %v", err)
	}
	second, err := ExchangeProtected(context.Background(), "www.google.com", []string{"A"}, "udp://47.251.184.18:53", "PROXY_US")
	if err != nil {
		t.Fatalf("second exchange: %v", err)
	}
	if factories.Load() != 2 || exchanges.Load() != 2 {
		t.Fatalf("factory/exchange calls = %d/%d, want 2/2", factories.Load(), exchanges.Load())
	}
	if first[0].IP == second[0].IP {
		t.Fatalf("second protected query reused old answer %s", first[0].IP)
	}
	if first[0].TTLSeconds != 123 || second[0].TTLSeconds != 123 {
		t.Fatalf("TTL evidence lost: first=%+v second=%+v", first, second)
	}
}

func TestProtectedDNSRejectsTCPUntilRawIPTCPExists(t *testing.T) {
	if _, _, err := parseProtectedUpstream("tcp://47.251.184.18:53"); err == nil {
		t.Fatal("TCP protected DNS must fail closed instead of using removed GLX stream")
	}
}
