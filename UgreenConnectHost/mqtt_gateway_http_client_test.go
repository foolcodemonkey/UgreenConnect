package main

import (
	"net/http"
	"testing"
)

func TestNewHTTPMqttGatewayClientUsesControlPlaneTransport(t *testing.T) {
	client := newHTTPMqttGatewayClient("http://gateway.example.test", "")
	transport, ok := client.client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type = %T, want *http.Transport", client.client.Transport)
	}
	if transport.DialContext == nil {
		t.Fatal("MQTT gateway HTTP client has no control-plane dialer")
	}
}
