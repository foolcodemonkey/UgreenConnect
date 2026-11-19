package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReloadCoreByControllerFlushesDNSStateAfterReload(t *testing.T) {
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-secret" {
			t.Fatalf("Authorization = %q, want bearer secret", got)
		}
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	addr := strings.TrimPrefix(server.URL, "http://")
	if err := reloadCoreByController(controllerTCP, addr, "test-secret"); err != nil {
		t.Fatalf("reloadCoreByController: %v", err)
	}

	want := []string{
		"PUT /configs?force=true",
		"POST /cache/fakeip/flush",
		"POST /cache/dns/flush",
	}
	if len(calls) != len(want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("calls = %v, want %v", calls, want)
		}
	}
}
