package config

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/netip"
	"os"
	"sort"
	"strings"
	"sync"

	LC "github.com/metacubex/mihomo/listener/config"
)

var ugreenConnectIPGroupCache sync.Map

func loadUgreenConnectRoutePlan(plan *LC.UgreenConnectRoutePlan) error {
	if plan == nil || !plan.Enabled() {
		return nil
	}
	if plan.SchemaVersion != 1 {
		return fmt.Errorf("unsupported schema-version %d", plan.SchemaVersion)
	}
	if strings.TrimSpace(plan.Version) == "" {
		return fmt.Errorf("version is required")
	}

	groups := make(map[string][]netip.Prefix, len(plan.IPGroups))
	for i := range plan.IPGroups {
		group := &plan.IPGroups[i]
		group.ID = strings.TrimSpace(group.ID)
		if group.ID == "" {
			return fmt.Errorf("ip-groups[%d].id is required", i)
		}
		if _, exists := groups[group.ID]; exists {
			return fmt.Errorf("duplicate ip group %q", group.ID)
		}
		prefixes, err := loadUgreenConnectIPGroup(*group)
		if err != nil {
			return fmt.Errorf("load ip group %q: %w", group.ID, err)
		}
		group.Prefixes = prefixes
		groups[group.ID] = prefixes
	}

	resolve := func(binding string, ids []string) ([]netip.Prefix, error) {
		var out []netip.Prefix
		for _, id := range ids {
			id = strings.TrimSpace(id)
			prefixes, exists := groups[id]
			if !exists {
				return nil, fmt.Errorf("%s references unknown ip group %q", binding, id)
			}
			out = append(out, prefixes...)
		}
		return canonicalUgreenConnectPrefixes(out), nil
	}
	var err error
	if plan.TunIncludes, err = resolve("tun-includes", plan.TunIncludeGroups); err != nil {
		return err
	}
	if plan.PhysicalExcludes, err = resolve("physical-excludes", plan.PhysicalExcludeGroups); err != nil {
		return err
	}
	if plan.TunOverrides, err = resolve("tun-overrides", plan.TunOverrideGroups); err != nil {
		return err
	}
	plan.PriorityPhysicalExcludes = canonicalUgreenConnectPrefixes(groups["policy-black"])
	plan.ProtectiveExcludes = canonicalUgreenConnectPrefixes(plan.ProtectiveExcludes)
	plan.DNSIngress = canonicalUgreenConnectPrefixes(plan.DNSIngress)
	return nil
}

func loadUgreenConnectIPGroup(group LC.UgreenConnectIPGroup) ([]netip.Prefix, error) {
	digest := strings.ToLower(strings.TrimSpace(group.Digest))
	if len(digest) != sha256.Size*2 {
		return nil, fmt.Errorf("invalid sha256 digest %q", group.Digest)
	}
	if cached, ok := ugreenConnectIPGroupCache.Load(digest); ok {
		return append([]netip.Prefix(nil), cached.([]netip.Prefix)...), nil
	}
	raw, err := os.ReadFile(strings.TrimSpace(group.File))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	actual := hex.EncodeToString(sum[:])
	if actual != digest {
		return nil, fmt.Errorf("digest mismatch: got %s want %s", actual, digest)
	}
	var prefixes []netip.Prefix
	for lineNo, line := range strings.Split(string(raw), "\n") {
		value := strings.TrimSpace(line)
		if value == "" || strings.HasPrefix(value, "#") {
			continue
		}
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			if addr, addrErr := netip.ParseAddr(value); addrErr == nil {
				prefix = netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen())
			} else {
				return nil, fmt.Errorf("line %d: %w", lineNo+1, err)
			}
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	prefixes = canonicalUgreenConnectPrefixes(prefixes)
	ugreenConnectIPGroupCache.Store(digest, append([]netip.Prefix(nil), prefixes...))
	return prefixes, nil
}

func canonicalUgreenConnectPrefixes(prefixes []netip.Prefix) []netip.Prefix {
	seen := make(map[netip.Prefix]struct{}, len(prefixes))
	out := make([]netip.Prefix, 0, len(prefixes))
	for _, prefix := range prefixes {
		if !prefix.IsValid() {
			continue
		}
		prefix = prefix.Masked()
		if _, exists := seen[prefix]; exists {
			continue
		}
		seen[prefix] = struct{}{}
		out = append(out, prefix)
	}
	sort.Slice(out, func(i, j int) bool {
		if cmp := out[i].Addr().Compare(out[j].Addr()); cmp != 0 {
			return cmp < 0
		}
		return out[i].Bits() < out[j].Bits()
	})
	return out
}
