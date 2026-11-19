package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const accWindowsRoutePlanSchemaVersion = 1

// accWindowsRoutePlan is the single source of truth for Windows TUN ingress.
// Core rules only select a GLX exit after a destination has entered the TUN.
type accWindowsRoutePlan struct {
	SchemaVersion      int      `json:"schemaVersion"`
	Version            string   `json:"version"`
	Mode               int      `json:"mode"`
	Direction          int      `json:"direction"`
	CaptureAll         bool     `json:"captureAll"`
	TunIncludes        []string `json:"tunIncludes,omitempty"`
	PhysicalExcludes   []string `json:"physicalExcludes,omitempty"`
	TunOverrides       []string `json:"tunOverrides,omitempty"`
	ProtectiveExcludes []string `json:"protectiveExcludes,omitempty"`
	DNSIngress         []string `json:"dnsIngress,omitempty"`
	StableGeoVersion   string   `json:"stableGeoVersion"`
	PolicyGroupVersion string   `json:"policyGroupVersion"`
	DynamicPoolVersion string   `json:"dynamicPoolVersion"`

	geoCNCIDRs           []string
	policyBlackCIDRs     []string
	policyWhiteCIDRs     []string
	dynamicWhiteCIDRs    []string
	bootstrapDNSCIDRs    []string
	legacyWhiteDNSGroups bool
}

type accWindowsIPGroupRef struct {
	ID         string
	Kind       string
	File       string
	Digest     string
	Generation string
}

type accWindowsRoutePlanManifest struct {
	GeoCN                 accWindowsIPGroupRef
	PolicyBlack           accWindowsIPGroupRef
	PolicyWhite           accWindowsIPGroupRef
	DynamicWhite          accWindowsIPGroupRef
	BootstrapWhiteDNS     accWindowsIPGroupRef
	TunIncludeGroups      []string
	PhysicalExcludeGroups []string
	TunOverrideGroups     []string
}

func buildAccelerationWindowsRoutePlan(ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string) accWindowsRoutePlan {
	_ = runtimeRules
	_ = resolveFile
	mode := normalizeAccMode(ctx.Mode)
	direction := normalizeAccDirection(ctx.Direction)

	plan := accWindowsRoutePlan{
		SchemaVersion:        accWindowsRoutePlanSchemaVersion,
		Mode:                 mode,
		Direction:            direction,
		CaptureAll:           true,
		StableGeoVersion:     routePlanHash("all-tun-rule-engine-v1"),
		PolicyGroupVersion:   routePlanHash("core-rules-own-business-policy-v1"),
		DynamicPoolVersion:   routePlanHash("white-dns-rules-only-v1"),
		legacyWhiteDNSGroups: true,
	}

	plan.refreshVersion()
	return plan
}

func (plan *accWindowsRoutePlan) disableLegacyWhiteDNSGroups() {
	plan.legacyWhiteDNSGroups = false
	plan.DynamicPoolVersion = ""
	plan.dynamicWhiteCIDRs = nil
	plan.bootstrapDNSCIDRs = nil
	plan.refreshVersion()
}

func (plan *accWindowsRoutePlan) refreshVersion() {
	plan.ProtectiveExcludes = canonicalRoutePrefixes(plan.ProtectiveExcludes)
	plan.DNSIngress = canonicalRoutePrefixes(plan.DNSIngress)
	plan.Version = routePlanHash(
		fmt.Sprint(plan.SchemaVersion), fmt.Sprint(plan.Mode), fmt.Sprint(plan.Direction), fmt.Sprint(plan.CaptureAll),
		strings.Join(plan.TunIncludes, "\n"), strings.Join(plan.PhysicalExcludes, "\n"), strings.Join(plan.TunOverrides, "\n"),
		strings.Join(plan.ProtectiveExcludes, "\n"), strings.Join(plan.DNSIngress, "\n"),
		plan.StableGeoVersion, plan.PolicyGroupVersion, plan.DynamicPoolVersion,
	)
}

func persistWindowsRoutePlanGroups(runtimeDir string, plan accWindowsRoutePlan) (accWindowsRoutePlanManifest, error) {
	groupDir := filepath.Join(runtimeDir, "ip-groups")
	if err := os.MkdirAll(groupDir, 0o755); err != nil {
		return accWindowsRoutePlanManifest{}, fmt.Errorf("create route plan group directory: %w", err)
	}

	write := func(id, kind, generation string, prefixes []string) (accWindowsIPGroupRef, error) {
		prefixes = canonicalRoutePrefixes(prefixes)
		content := []byte(strings.Join(prefixes, "\n"))
		if len(content) > 0 {
			content = append(content, '\n')
		}
		digestBytes := sha256.Sum256(content)
		digest := hex.EncodeToString(digestBytes[:])
		path := filepath.Join(groupDir, id+"-"+digest+".cidr")
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return accWindowsIPGroupRef{ID: id, Kind: kind, File: path, Digest: digest, Generation: generation}, nil
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, content, 0o644); err != nil {
			return accWindowsIPGroupRef{}, fmt.Errorf("write route plan group %s: %w", id, err)
		}
		if err := os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
			if current, readErr := os.ReadFile(path); readErr != nil || string(current) != string(content) {
				return accWindowsIPGroupRef{}, fmt.Errorf("publish route plan group %s: %w", id, err)
			}
		}
		return accWindowsIPGroupRef{ID: id, Kind: kind, File: path, Digest: digest, Generation: generation}, nil
	}

	manifest := accWindowsRoutePlanManifest{}
	var err error
	if manifest.GeoCN, err = write("geo-cn", "stable-geo", plan.StableGeoVersion, plan.geoCNCIDRs); err != nil {
		return accWindowsRoutePlanManifest{}, err
	}
	if manifest.PolicyBlack, err = write("policy-black", "static-policy", plan.PolicyGroupVersion, plan.policyBlackCIDRs); err != nil {
		return accWindowsRoutePlanManifest{}, err
	}
	if manifest.PolicyWhite, err = write("policy-white", "static-policy", plan.PolicyGroupVersion, plan.policyWhiteCIDRs); err != nil {
		return accWindowsRoutePlanManifest{}, err
	}
	if plan.legacyWhiteDNSGroups {
		if manifest.DynamicWhite, err = write("white-dns-dynamic", "dynamic", plan.DynamicPoolVersion, plan.dynamicWhiteCIDRs); err != nil {
			return accWindowsRoutePlanManifest{}, err
		}
		if manifest.BootstrapWhiteDNS, err = write("white-dns-bootstrap", "static-policy", plan.PolicyGroupVersion, plan.bootstrapDNSCIDRs); err != nil {
			return accWindowsRoutePlanManifest{}, err
		}
	}

	return manifest, nil
}

func appendWindowsRoutePlanYAML(sb *strings.Builder, plan accWindowsRoutePlan, manifest accWindowsRoutePlanManifest) {
	sb.WriteString("  ugreenconnect-route-plan:\n")
	sb.WriteString(fmt.Sprintf("    schema-version: %d\n", plan.SchemaVersion))
	sb.WriteString(fmt.Sprintf("    version: %q\n", plan.Version))
	sb.WriteString(fmt.Sprintf("    mode: %d\n", plan.Mode))
	sb.WriteString(fmt.Sprintf("    direction: %d\n", plan.Direction))
	sb.WriteString(fmt.Sprintf("    capture-all: %t\n", plan.CaptureAll))
	sb.WriteString(fmt.Sprintf("    stable-geo-version: %q\n", plan.StableGeoVersion))
	sb.WriteString(fmt.Sprintf("    policy-group-version: %q\n", plan.PolicyGroupVersion))
	if plan.DynamicPoolVersion != "" {
		sb.WriteString(fmt.Sprintf("    dynamic-pool-version: %q\n", plan.DynamicPoolVersion))
	}
	sb.WriteString("    ip-groups:\n")
	for _, group := range []accWindowsIPGroupRef{manifest.GeoCN, manifest.PolicyBlack, manifest.PolicyWhite, manifest.BootstrapWhiteDNS, manifest.DynamicWhite} {
		if strings.TrimSpace(group.ID) == "" {
			continue
		}
		sb.WriteString(fmt.Sprintf("      - id: %s\n", group.ID))
		sb.WriteString(fmt.Sprintf("        kind: %s\n", group.Kind))
		sb.WriteString(fmt.Sprintf("        file: %q\n", group.File))
		sb.WriteString(fmt.Sprintf("        digest: %q\n", group.Digest))
		sb.WriteString(fmt.Sprintf("        generation: %q\n", group.Generation))
	}
	appendRoutePlanGroupBindingYAML(sb, "tun-includes", manifest.TunIncludeGroups)
	appendRoutePlanGroupBindingYAML(sb, "physical-excludes", manifest.PhysicalExcludeGroups)
	appendRoutePlanGroupBindingYAML(sb, "tun-overrides", manifest.TunOverrideGroups)
	appendRoutePlanPrefixYAML(sb, "protective-excludes", plan.ProtectiveExcludes)
	appendRoutePlanPrefixYAML(sb, "dns-ingress", plan.DNSIngress)
}

func accelerationWhiteDNSServerCIDRs(ctx accRoutingContext, resolveFile func(string) string) []string {
	var out []string
	for _, group := range ctx.Groups {
		for _, server := range readACCGroupWhiteDNSServers(group.Group, resolveFile) {
			dialAddress, ok := normalizeWhiteDNSServerDialAddress(server)
			if !ok {
				continue
			}
			host, _, err := net.SplitHostPort(dialAddress)
			if err != nil {
				host = dialAddress
			}
			addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
			if err != nil {
				continue
			}
			addr = addr.Unmap()
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()).String())
		}
	}
	return canonicalRoutePrefixes(out)
}

func appendRoutePlanGroupBindingYAML(sb *strings.Builder, name string, groups []string) {
	if len(groups) == 0 {
		sb.WriteString(fmt.Sprintf("    %s: []\n", name))
		return
	}
	sb.WriteString(fmt.Sprintf("    %s:\n", name))
	for _, group := range groups {
		sb.WriteString(fmt.Sprintf("      - %s\n", group))
	}
}

func appendRoutePlanPrefixYAML(sb *strings.Builder, name string, prefixes []string) {
	prefixes = canonicalRoutePrefixes(prefixes)
	if len(prefixes) == 0 {
		sb.WriteString(fmt.Sprintf("    %s: []\n", name))
		return
	}
	sb.WriteString(fmt.Sprintf("    %s:\n", name))
	for _, prefix := range prefixes {
		sb.WriteString(fmt.Sprintf("      - %s\n", prefix))
	}
}

func accelerationStaticWhiteCIDRs(ctx accRoutingContext, runtimeRules runtimePolicyRules, resolveFile func(string) string) []string {
	out := make([]string, 0, len(runtimeRules.ProxyCIDRs))
	for _, group := range ctx.Groups {
		out = append(out, decodeACCGroupPolicyRules(group.Group, resolveFile).ProxyCIDRs...)
	}
	out = append(out, runtimeRules.ProxyCIDRs...)
	return canonicalRoutePrefixes(out)
}

func canonicalRoutePrefixes(raw []string) []string {
	prefixes := make([]netip.Prefix, 0, len(raw))
	seen := make(map[netip.Prefix]struct{}, len(raw))
	for _, value := range raw {
		prefix, ok := parsePolicyPrefix(value)
		if !ok {
			continue
		}
		prefix = prefix.Masked()
		if _, exists := seen[prefix]; exists {
			continue
		}
		seen[prefix] = struct{}{}
		prefixes = append(prefixes, prefix)
	}
	sort.Slice(prefixes, func(i, j int) bool {
		if cmp := prefixes[i].Addr().Compare(prefixes[j].Addr()); cmp != 0 {
			return cmp < 0
		}
		return prefixes[i].Bits() < prefixes[j].Bits()
	})
	out := make([]string, len(prefixes))
	for i, prefix := range prefixes {
		out[i] = prefix.String()
	}
	return out
}

func removePrefixesCoveredBy(prefixes, blockers []string) []string {
	blocked := make([]netip.Prefix, 0, len(blockers))
	for _, raw := range blockers {
		if prefix, err := netip.ParsePrefix(raw); err == nil {
			blocked = append(blocked, prefix.Masked())
		}
	}
	out := make([]string, 0, len(prefixes))
	for _, raw := range prefixes {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil {
			continue
		}
		covered := false
		for _, blocker := range blocked {
			if blocker.Addr().BitLen() == prefix.Addr().BitLen() && blocker.Bits() <= prefix.Bits() && blocker.Contains(prefix.Addr()) {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, prefix.String())
		}
	}
	return out
}

func routePlanHash(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		_, _ = h.Write([]byte(part))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}
