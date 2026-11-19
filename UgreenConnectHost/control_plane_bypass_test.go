package main

import (
	"context"
	"net"
	"testing"

	mqttgateway "github.com/oceanbluecloud/UgreenConnect/mihomo-host/internal/mqttgateway"
)

func TestResolveControlPlaneBypassCIDRsUsesDedicatedResolver(t *testing.T) {
	original := lookupControlPlaneIPAddr
	t.Cleanup(func() { lookupControlPlaneIPAddr = original })
	lookupControlPlaneIPAddr = func(_ context.Context, domain string) ([]net.IPAddr, error) {
		if domain != "control.example.test" {
			t.Fatalf("lookup domain = %q", domain)
		}
		return []net.IPAddr{{IP: net.ParseIP("203.0.113.9")}}, nil
	}

	s := &supervisor{}
	got := s.resolveControlPlaneBypassCIDRs([]string{"control.example.test"})
	if !stringSliceContains(got, "203.0.113.9/32") {
		t.Fatalf("resolved control-plane CIDRs = %v", got)
	}
}

func TestMQTTBrokerControlPlaneURLsIncludesEveryConfiguredBroker(t *testing.T) {
	cfg := mqttgateway.Config{
		BrokerURL: "tls://112.74.102.10:8883",
		Brokers: []string{
			"tcp://broker-a.example.test:1883",
			"tls://broker-b.example.test:8883",
		},
	}

	got := mqttBrokerControlPlaneURLs(cfg)
	for _, want := range []string{
		"tls://112.74.102.10:8883",
		"tcp://broker-a.example.test:1883",
		"tls://broker-b.example.test:8883",
	} {
		if !stringSliceContains(got, want) {
			t.Fatalf("MQTT control-plane URLs %v missing %q", got, want)
		}
	}

	bypass := buildControlPlaneBypassTargets(got, nil)
	if !stringSliceContains(bypass.CIDRs, "112.74.102.10/32") {
		t.Fatalf("MQTT broker IP missing from protective CIDRs: %v", bypass.CIDRs)
	}
	for _, domain := range []string{"broker-a.example.test", "broker-b.example.test"} {
		if !stringSliceContains(bypass.Domains, domain) {
			t.Fatalf("MQTT broker domain missing from control-plane targets: %v", bypass.Domains)
		}
	}
}

func TestCurrentControlPlaneBypassTargetsIncludesMQTTBrokerIP(t *testing.T) {
	s := &supervisor{
		controlPlaneExtraURLs: []string{"tls://112.74.102.10:8883"},
	}

	got := s.currentControlPlaneBypassTargets()
	if !stringSliceContains(got.CIDRs, "112.74.102.10/32") {
		t.Fatalf("control-plane CIDRs = %v, want MQTT broker /32", got.CIDRs)
	}
}
