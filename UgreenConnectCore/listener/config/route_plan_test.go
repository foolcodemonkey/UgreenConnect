package config

import (
	"net/netip"
	"testing"
)

func TestPatchDynamicGroupChecksGenerationAndRebuildsBindings(t *testing.T) {
	oldIP := netip.MustParsePrefix("142.250.72.196/32")
	newIP := netip.MustParsePrefix("142.250.72.197/32")
	plan := UgreenConnectRoutePlan{
		Version: "plan-1",
		IPGroups: []UgreenConnectIPGroup{{
			ID: "white-dns-dynamic", Kind: "dynamic", Generation: "1", Prefixes: []netip.Prefix{oldIP},
		}},
		TunOverrideGroups: []string{"white-dns-dynamic"},
	}
	if err := plan.RebuildEffectiveGroups(); err != nil {
		t.Fatal(err)
	}
	if err := plan.PatchDynamicGroup("white-dns-dynamic", "0", "2", "plan-2", "pool-2", []netip.Prefix{newIP}, []netip.Prefix{oldIP}); err == nil {
		t.Fatal("generation conflict was accepted")
	}
	if err := plan.PatchDynamicGroup("white-dns-dynamic", "1", "2", "plan-2", "pool-2", []netip.Prefix{newIP}, []netip.Prefix{oldIP}); err != nil {
		t.Fatalf("patch dynamic group: %v", err)
	}
	if len(plan.TunOverrides) != 1 || plan.TunOverrides[0] != newIP || plan.Version != "plan-2" {
		t.Fatalf("patched plan = %+v", plan)
	}
}

func TestTunEqualBaseIgnoresRoutePlanGenerationButEqualDoesNot(t *testing.T) {
	a := Tun{Enable: true, AutoRoute: true, UgreenConnectRoutePlan: UgreenConnectRoutePlan{SchemaVersion: 1, Version: "plan-1"}}
	b := a
	b.UgreenConnectRoutePlan.Version = "plan-2"
	if a.Equal(b) {
		t.Fatal("Tun.Equal ignored a route plan version change")
	}
	if !a.EqualBase(b) {
		t.Fatal("route plan-only change would rebuild the TUN base")
	}
}
