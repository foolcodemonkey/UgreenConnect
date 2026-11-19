package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestBuildAccelerationWindowsRoutePlanByModeAndDirection(t *testing.T) {
	base := accRoutingContext{
		GeoIPReady:              true,
		CNCIDRs:                 []string{"10.0.0.0/8"},
		DynamicWhiteDomainCIDRs: []string{"142.250.72.196/32"},
	}
	rules := runtimePolicyRules{
		DirectCIDRs: []string{"198.51.100.0/24"},
		ProxyCIDRs:  []string{"8.8.8.8/32"},
	}

	tests := []struct {
		name             string
		mode             int
		direction        int
		captureAll       bool
		tunIncludes      []string
		physicalExcludes []string
		tunOverrides     []string
	}{
		{
			name:       "full tunnel",
			mode:       accModeFullTunnel,
			captureAll: true,
		},
		{
			name:       "full acceleration outbound",
			mode:       accModeFull,
			direction:  accDirectionOutbound,
			captureAll: true,
		},
		{
			name:       "full acceleration inbound",
			mode:       accModeFull,
			direction:  accDirectionInbound,
			captureAll: true,
		},
		{
			name:       "targeted",
			mode:       accModeTargeted,
			captureAll: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := base
			ctx.Mode = tt.mode
			ctx.Direction = tt.direction
			plan := buildAccelerationWindowsRoutePlan(ctx, rules, nil)
			if plan.CaptureAll != tt.captureAll {
				t.Fatalf("CaptureAll = %t, want %t", plan.CaptureAll, tt.captureAll)
			}
			if !reflect.DeepEqual(plan.TunIncludes, tt.tunIncludes) {
				t.Fatalf("TunIncludes = %v, want %v", plan.TunIncludes, tt.tunIncludes)
			}
			if !reflect.DeepEqual(plan.PhysicalExcludes, tt.physicalExcludes) {
				t.Fatalf("PhysicalExcludes = %v, want %v", plan.PhysicalExcludes, tt.physicalExcludes)
			}
			if !reflect.DeepEqual(plan.TunOverrides, tt.tunOverrides) {
				t.Fatalf("TunOverrides = %v, want %v", plan.TunOverrides, tt.tunOverrides)
			}
			if plan.Version == "" || plan.StableGeoVersion == "" || plan.PolicyGroupVersion == "" || plan.DynamicPoolVersion == "" {
				t.Fatalf("route plan versions are incomplete: %+v", plan)
			}
		})
	}
}

func TestPersistWindowsRoutePlanGroupsKeepsLargeCIDRSetsOutOfYAML(t *testing.T) {
	cn := make([]string, 0, 1024)
	for i := 0; i < 1024; i++ {
		cn = append(cn, fmt.Sprintf("10.%d.%d.0/24", i/256, i%256))
	}
	ctx := accRoutingContext{
		Mode:       accModeFull,
		Direction:  accDirectionOutbound,
		GeoIPReady: true,
		CNCIDRs:    cn,
	}
	plan := buildAccelerationWindowsRoutePlan(ctx, runtimePolicyRules{
		DirectCIDRs: []string{"198.51.100.0/24"},
		ProxyCIDRs:  []string{"8.8.8.8/32"},
	}, nil)

	manifest, err := persistWindowsRoutePlanGroups(t.TempDir(), plan)
	if err != nil {
		t.Fatalf("persist route groups: %v", err)
	}
	var out strings.Builder
	appendWindowsRoutePlanYAML(&out, plan, manifest)
	yaml := out.String()
	if strings.Contains(yaml, "10.0.0.0/24") || strings.Contains(yaml, "198.51.100.0/24") {
		t.Fatalf("large/static CIDRs leaked into main YAML:\n%s", yaml)
	}
	if !strings.Contains(yaml, "ugreenconnect-route-plan:") || !strings.Contains(yaml, "stable-geo-version:") {
		t.Fatalf("route plan manifest missing from YAML:\n%s", yaml)
	}
	for _, group := range []accWindowsIPGroupRef{manifest.GeoCN, manifest.PolicyBlack, manifest.PolicyWhite, manifest.BootstrapWhiteDNS, manifest.DynamicWhite} {
		if group.File == "" || group.Digest == "" {
			t.Fatalf("incomplete group reference: %+v", group)
		}
		if _, err := os.Stat(filepath.Clean(group.File)); err != nil {
			t.Fatalf("group file %q: %v", group.File, err)
		}
	}
	if info, err := os.Stat(manifest.GeoCN.File); err != nil || info.Size() != 0 {
		t.Fatalf("GeoIP CIDRs should not be materialized for all-TUN routing: info=%v err=%v", info, err)
	}
}

func TestFlowL3WindowsRoutePlanOmitsLegacyWhiteDNSGroups(t *testing.T) {
	plan := buildAccelerationWindowsRoutePlan(accRoutingContext{Mode: accModeTargeted}, runtimePolicyRules{}, nil)
	plan.disableLegacyWhiteDNSGroups()
	manifest, err := persistWindowsRoutePlanGroups(t.TempDir(), plan)
	if err != nil {
		t.Fatalf("persist FlowL3 route groups: %v", err)
	}
	if manifest.DynamicWhite.ID != "" || manifest.BootstrapWhiteDNS.ID != "" {
		t.Fatalf("FlowL3 retained legacy whiteDns groups: dynamic=%+v bootstrap=%+v", manifest.DynamicWhite, manifest.BootstrapWhiteDNS)
	}
	var out strings.Builder
	appendWindowsRoutePlanYAML(&out, plan, manifest)
	yaml := out.String()
	for _, forbidden := range []string{"white-dns-dynamic", "white-dns-bootstrap", "dynamic-pool-version"} {
		if strings.Contains(yaml, forbidden) {
			t.Fatalf("FlowL3 route plan contains %q:\n%s", forbidden, yaml)
		}
	}
}

func TestBuildAccelerationWindowsRoutePlanBlackCIDRWinsExactWhite(t *testing.T) {
	ctx := accRoutingContext{
		Mode:                    accModeTargeted,
		DynamicWhiteDomainCIDRs: []string{"203.0.113.7/32"},
	}
	rules := runtimePolicyRules{
		DirectCIDRs: []string{"203.0.113.7/32"},
		ProxyCIDRs:  []string{"203.0.113.7/32", "8.8.8.8/32"},
	}

	plan := buildAccelerationWindowsRoutePlan(ctx, rules, nil)
	if !plan.CaptureAll || len(plan.TunIncludes) != 0 {
		t.Fatalf("all-TUN plan = %+v", plan)
	}
	if len(plan.PhysicalExcludes) != 0 || len(plan.TunOverrides) != 0 {
		t.Fatalf("business policy leaked into Windows routes: %+v", plan)
	}
}

func TestBuildAccelerationWindowsRoutePlanIgnoresBusinessPolicyChanges(t *testing.T) {
	ctx := accRoutingContext{
		Mode:                    accModeFull,
		Direction:               accDirectionOutbound,
		GeoIPReady:              true,
		CNCIDRs:                 []string{"10.1.0.0/16", "10.0.0.0/16", "10.0.0.0/16"},
		DynamicWhiteDomainCIDRs: []string{"142.250.72.196/32"},
	}
	rulesA := runtimePolicyRules{DirectCIDRs: []string{"198.51.100.0/24"}, ProxyCIDRs: []string{"8.8.8.8/32"}}
	rulesB := runtimePolicyRules{DirectCIDRs: []string{"198.51.100.0/24", "198.51.100.0/24"}, ProxyCIDRs: []string{"8.8.8.8/32"}}

	a := buildAccelerationWindowsRoutePlan(ctx, rulesA, nil)
	b := buildAccelerationWindowsRoutePlan(ctx, rulesB, nil)
	if a.Version != b.Version {
		t.Fatalf("equivalent plans have different versions: %s != %s", a.Version, b.Version)
	}

	ctx.DynamicWhiteDomainCIDRs = append(ctx.DynamicWhiteDomainCIDRs, "142.250.72.197/32")
	c := buildAccelerationWindowsRoutePlan(ctx, rulesA, nil)
	if c.StableGeoVersion != a.StableGeoVersion {
		t.Fatalf("dynamic white update changed StableGeoVersion: %s != %s", c.StableGeoVersion, a.StableGeoVersion)
	}
	if c.DynamicPoolVersion != a.DynamicPoolVersion || c.Version != a.Version {
		t.Fatal("whiteDns business-rule update changed all-TUN Windows route plan")
	}
}
