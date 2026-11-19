package main

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestDiffRoutePrefixStringsOnlyReturnsDynamicChanges(t *testing.T) {
	add, remove := diffRoutePrefixStrings(
		[]string{"142.250.72.196/32", "2607:f8b0::1/128"},
		[]string{"142.250.72.197/32", "2607:f8b0::1/128"},
	)
	if !reflect.DeepEqual(add, []string{"142.250.72.197/32"}) {
		t.Fatalf("add = %v", add)
	}
	if !reflect.DeepEqual(remove, []string{"142.250.72.196/32"}) {
		t.Fatalf("remove = %v", remove)
	}
}

func TestVerifyCoreRoutePlanReadyChecksTargetVersion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/runtime/route-plan" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"state":"READY","version":"plan-v2","stableInstallKey":"key-v2","routeCount":42}`))
	}))
	defer server.Close()

	s := &supervisor{kind: controllerTCP, addr: strings.TrimPrefix(server.URL, "http://")}
	config := []byte("tun:\n  ugreenconnect-route-plan:\n    version: plan-v2\n")
	if err := s.verifyCoreRoutePlanReady(config); err != nil {
		t.Fatalf("verify route plan: %v", err)
	}
}
