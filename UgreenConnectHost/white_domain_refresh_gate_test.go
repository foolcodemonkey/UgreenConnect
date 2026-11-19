package main

import "testing"

func TestWhiteDomainRefreshBypassesUnchangedConfigGate(t *testing.T) {
	for _, source := range []string{"acc-white-domain-refresh", "acc-white-domain-refresh-retry"} {
		if !isForcedDataPlaneRefreshSource(source) {
			t.Fatalf("source %q should force protected DNS refresh", source)
		}
	}
	if isForcedDataPlaneRefreshSource("acc-push") {
		t.Fatal("ordinary ACC push should still use unchanged-config dedup")
	}
}
