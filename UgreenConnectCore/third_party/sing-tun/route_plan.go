package tun

import (
	"net/netip"
	"sort"
	"time"
)

type UgreenConnectRoutePlan struct {
	Version                  string
	StableGeoVersion         string
	PolicyGroupVersion       string
	DynamicPoolVersion       string
	CaptureAll               bool
	TunIncludes              []netip.Prefix
	PhysicalExcludes         []netip.Prefix
	TunOverrides             []netip.Prefix
	PriorityPhysicalExcludes []netip.Prefix
	ProtectiveExcludes       []netip.Prefix
	DNSIngress               []netip.Prefix
}

type UgreenConnectRoutePlanUpdater interface {
	UpdateUgreenConnectRoutePlan(plan UgreenConnectRoutePlan) error
}

type UgreenConnectRoutePlanStatus struct {
	State            string        `json:"state"`
	Version          string        `json:"version,omitempty"`
	RouteCount       int           `json:"routeCount"`
	Added            int           `json:"added"`
	Removed          int           `json:"removed"`
	Unchanged        int           `json:"unchanged"`
	Elapsed          time.Duration `json:"elapsed"`
	UpdatedAt        time.Time     `json:"updatedAt,omitempty"`
	Error            string        `json:"error,omitempty"`
	StableInstallKey string        `json:"stableInstallKey,omitempty"`
}

type UgreenConnectRoutePlanStatusProvider interface {
	UgreenConnectRoutePlanStatus() UgreenConnectRoutePlanStatus
}

func (p UgreenConnectRoutePlan) Enabled() bool {
	return p.Version != ""
}

type ugreenConnectRouteTarget uint8

const (
	ugreenConnectRouteTun ugreenConnectRouteTarget = iota + 1
	ugreenConnectRoutePhysical
)

type ugreenConnectRoute struct {
	Prefix netip.Prefix
	Target ugreenConnectRouteTarget
}

type ugreenConnectRouteDiff struct {
	Add       []ugreenConnectRoute
	Remove    []ugreenConnectRoute
	Unchanged int
}

func buildUgreenConnectDesiredRoutes(plan UgreenConnectRoutePlan, hasIPv4, hasIPv6 bool) map[netip.Prefix]ugreenConnectRouteTarget {
	desired := make(map[netip.Prefix]ugreenConnectRouteTarget)
	add := func(prefixes []netip.Prefix, target ugreenConnectRouteTarget) {
		for _, prefix := range prefixes {
			if !prefix.IsValid() || (prefix.Addr().Is4() && !hasIPv4) || (prefix.Addr().Is6() && !hasIPv6) {
				continue
			}
			if target == ugreenConnectRoutePhysical && prefix.Addr().IsLoopback() {
				continue
			}
			desired[prefix.Masked()] = target
		}
	}
	if plan.CaptureAll {
		if hasIPv4 {
			desired[netip.PrefixFrom(netip.IPv4Unspecified(), 0)] = ugreenConnectRouteTun
		}
		if hasIPv6 {
			desired[netip.PrefixFrom(netip.IPv6Unspecified(), 0)] = ugreenConnectRouteTun
		}
	} else {
		add(plan.TunIncludes, ugreenConnectRouteTun)
	}
	add(plan.DNSIngress, ugreenConnectRouteTun)

	// Geo/mode physical routes override the capture-all base, then whitelist
	// overrides take precedence for an equal or more-specific prefix.
	add(plan.PhysicalExcludes, ugreenConnectRoutePhysical)
	add(plan.TunOverrides, ugreenConnectRouteTun)

	// Explicit blacklists and protective routes have final say for an exact
	// prefix. A narrower blacklist also wins by longest-prefix routing.
	add(plan.PriorityPhysicalExcludes, ugreenConnectRoutePhysical)
	add(plan.ProtectiveExcludes, ugreenConnectRoutePhysical)
	return desired
}

func diffUgreenConnectRoutes(current, desired map[netip.Prefix]ugreenConnectRouteTarget) ugreenConnectRouteDiff {
	var diff ugreenConnectRouteDiff
	for prefix, target := range desired {
		currentTarget, exists := current[prefix]
		if exists && currentTarget == target {
			diff.Unchanged++
			continue
		}
		if exists {
			diff.Remove = append(diff.Remove, ugreenConnectRoute{Prefix: prefix, Target: currentTarget})
		}
		diff.Add = append(diff.Add, ugreenConnectRoute{Prefix: prefix, Target: target})
	}
	for prefix, target := range current {
		if _, exists := desired[prefix]; !exists {
			diff.Remove = append(diff.Remove, ugreenConnectRoute{Prefix: prefix, Target: target})
		}
	}
	sortUgreenConnectRoutes(diff.Add)
	sortUgreenConnectRoutes(diff.Remove)
	return diff
}

func sortUgreenConnectRoutes(routes []ugreenConnectRoute) {
	sort.Slice(routes, func(i, j int) bool {
		if cmp := routes[i].Prefix.Addr().Compare(routes[j].Prefix.Addr()); cmp != 0 {
			return cmp < 0
		}
		if routes[i].Prefix.Bits() != routes[j].Prefix.Bits() {
			return routes[i].Prefix.Bits() < routes[j].Prefix.Bits()
		}
		return routes[i].Target < routes[j].Target
	})
}
