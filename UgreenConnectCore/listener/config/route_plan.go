package config

import (
	"fmt"
	"net/netip"
	"strings"

	"go4.org/netipx"
	"golang.org/x/exp/slices"
)

func (p *UgreenConnectRoutePlan) RebuildEffectiveGroups() error {
	groups := make(map[string][]netip.Prefix, len(p.IPGroups))
	for _, group := range p.IPGroups {
		if _, exists := groups[group.ID]; exists {
			return fmt.Errorf("duplicate ip group %q", group.ID)
		}
		groups[group.ID] = append([]netip.Prefix(nil), group.Prefixes...)
	}
	resolve := func(binding string, ids []string) ([]netip.Prefix, error) {
		var out []netip.Prefix
		for _, id := range ids {
			prefixes, exists := groups[id]
			if !exists {
				return nil, fmt.Errorf("%s references unknown ip group %q", binding, id)
			}
			out = append(out, prefixes...)
		}
		slices.SortFunc(out, netipx.ComparePrefix)
		return slices.Compact(out), nil
	}
	var err error
	if p.TunIncludes, err = resolve("tun-includes", p.TunIncludeGroups); err != nil {
		return err
	}
	if p.PhysicalExcludes, err = resolve("physical-excludes", p.PhysicalExcludeGroups); err != nil {
		return err
	}
	if p.TunOverrides, err = resolve("tun-overrides", p.TunOverrideGroups); err != nil {
		return err
	}
	p.PriorityPhysicalExcludes = append([]netip.Prefix(nil), groups["policy-black"]...)
	slices.SortFunc(p.PriorityPhysicalExcludes, netipx.ComparePrefix)
	return nil
}

func (p *UgreenConnectRoutePlan) PatchDynamicGroup(id, baseGeneration, generation, planVersion, dynamicPoolVersion string, add, remove []netip.Prefix) error {
	id = strings.TrimSpace(id)
	for i := range p.IPGroups {
		group := &p.IPGroups[i]
		if group.ID != id {
			continue
		}
		if group.Kind != "dynamic" {
			return fmt.Errorf("ip group %q is %q, not dynamic", id, group.Kind)
		}
		if group.Generation != strings.TrimSpace(baseGeneration) {
			return fmt.Errorf("generation conflict for %q: current=%s base=%s", id, group.Generation, baseGeneration)
		}
		members := make(map[netip.Prefix]struct{}, len(group.Prefixes)+len(add))
		for _, prefix := range group.Prefixes {
			if prefix.IsValid() {
				members[prefix.Masked()] = struct{}{}
			}
		}
		for _, prefix := range remove {
			if prefix.IsValid() {
				delete(members, prefix.Masked())
			}
		}
		for _, prefix := range add {
			if prefix.IsValid() {
				members[prefix.Masked()] = struct{}{}
			}
		}
		group.Prefixes = group.Prefixes[:0]
		for prefix := range members {
			group.Prefixes = append(group.Prefixes, prefix)
		}
		slices.SortFunc(group.Prefixes, netipx.ComparePrefix)
		group.Generation = strings.TrimSpace(generation)
		p.Version = strings.TrimSpace(planVersion)
		p.DynamicPoolVersion = strings.TrimSpace(dynamicPoolVersion)
		return p.RebuildEffectiveGroups()
	}
	return fmt.Errorf("dynamic ip group %q not found", id)
}
