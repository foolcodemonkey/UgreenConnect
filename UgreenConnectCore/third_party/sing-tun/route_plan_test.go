package tun

import (
	"net/netip"
	"testing"
)

func TestBuildUgreenConnectDesiredRoutesOutbound(t *testing.T) {
	plan := UgreenConnectRoutePlan{
		Version:          "v1",
		CaptureAll:       true,
		PhysicalExcludes: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
		TunOverrides:     []netip.Prefix{netip.MustParsePrefix("10.1.2.3/32")},
	}
	desired := buildUgreenConnectDesiredRoutes(plan, true, false)

	wants := map[netip.Prefix]ugreenConnectRouteTarget{
		netip.MustParsePrefix("0.0.0.0/0"):   ugreenConnectRouteTun,
		netip.MustParsePrefix("10.0.0.0/8"):  ugreenConnectRoutePhysical,
		netip.MustParsePrefix("10.1.2.3/32"): ugreenConnectRouteTun,
	}
	if len(desired) != len(wants) {
		t.Fatalf("desired = %v, want %v", desired, wants)
	}
	for prefix, target := range wants {
		if got, ok := desired[prefix]; !ok || got != target {
			t.Fatalf("route %s = %v,%t want %v", prefix, got, ok, target)
		}
	}
}

func TestDiffUgreenConnectRoutesDynamicChangeKeepsStableGeo(t *testing.T) {
	cnA := netip.MustParsePrefix("10.0.0.0/8")
	cnB := netip.MustParsePrefix("100.64.0.0/10")
	oldIP := netip.MustParsePrefix("142.250.72.196/32")
	newIP := netip.MustParsePrefix("142.250.72.197/32")
	current := buildUgreenConnectDesiredRoutes(UgreenConnectRoutePlan{
		CaptureAll:       true,
		PhysicalExcludes: []netip.Prefix{cnA, cnB},
		TunOverrides:     []netip.Prefix{oldIP},
	}, true, false)
	desired := buildUgreenConnectDesiredRoutes(UgreenConnectRoutePlan{
		CaptureAll:       true,
		PhysicalExcludes: []netip.Prefix{cnA, cnB},
		TunOverrides:     []netip.Prefix{newIP},
	}, true, false)

	diff := diffUgreenConnectRoutes(current, desired)
	if len(diff.Add) != 1 || diff.Add[0].Prefix != newIP || diff.Add[0].Target != ugreenConnectRouteTun {
		t.Fatalf("Add = %+v, want new dynamic /32 only", diff.Add)
	}
	if len(diff.Remove) != 1 || diff.Remove[0].Prefix != oldIP || diff.Remove[0].Target != ugreenConnectRouteTun {
		t.Fatalf("Remove = %+v, want old dynamic /32 only", diff.Remove)
	}
	if diff.Unchanged != 3 { // default route plus two stable CN routes
		t.Fatalf("Unchanged = %d, want 3", diff.Unchanged)
	}
}

func TestBuildUgreenConnectDesiredRoutesBlackWinsSamePrefix(t *testing.T) {
	prefix := netip.MustParsePrefix("203.0.113.7/32")
	desired := buildUgreenConnectDesiredRoutes(UgreenConnectRoutePlan{
		TunIncludes:              []netip.Prefix{prefix},
		PriorityPhysicalExcludes: []netip.Prefix{prefix},
	}, true, false)
	if got := desired[prefix]; got != ugreenConnectRoutePhysical {
		t.Fatalf("same-prefix target = %v, want physical blacklist", got)
	}
}

func TestBuildUgreenConnectDesiredRoutesWhiteOverridesEqualGeoPrefix(t *testing.T) {
	prefix := netip.MustParsePrefix("203.0.113.0/24")
	desired := buildUgreenConnectDesiredRoutes(UgreenConnectRoutePlan{
		CaptureAll:       true,
		PhysicalExcludes: []netip.Prefix{prefix},
		TunOverrides:     []netip.Prefix{prefix},
	}, true, false)
	if got := desired[prefix]; got != ugreenConnectRouteTun {
		t.Fatalf("same-prefix whitelist target = %v, want TUN over GeoIP", got)
	}
}

func TestBuildUgreenConnectDesiredRoutesDoesNotRedirectLoopbackToPhysicalGateway(t *testing.T) {
	desired := buildUgreenConnectDesiredRoutes(UgreenConnectRoutePlan{
		CaptureAll:         true,
		ProtectiveExcludes: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")},
	}, true, true)
	if _, exists := desired[netip.MustParsePrefix("127.0.0.0/8")]; exists {
		t.Fatal("IPv4 loopback was redirected to a physical gateway")
	}
	if _, exists := desired[netip.MustParsePrefix("::1/128")]; exists {
		t.Fatal("IPv6 loopback was redirected to a physical gateway")
	}
}
