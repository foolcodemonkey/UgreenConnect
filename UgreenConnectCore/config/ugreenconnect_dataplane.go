package config

import (
	"fmt"
	"net/netip"
	"strings"

	"github.com/metacubex/mihomo/component/flowl3"
	C "github.com/metacubex/mihomo/constant"
)

type RawUgreenConnectDataplane struct {
	SchemaVersion   int                      `yaml:"schema-version" json:"schema-version"`
	Mode            string                   `yaml:"mode" json:"mode"`
	Generation      uint64                   `yaml:"generation" json:"generation"`
	RequiredExitSet []string                 `yaml:"required-exit-set" json:"required-exit-set"`
	VNetIPv4        string                   `yaml:"vnet-ipv4" json:"vnet-ipv4"`
	FlowL3          RawUgreenConnectFlowL3    `yaml:"flow-l3" json:"flow-l3"`
	Transport       RawUgreenConnectTransport `yaml:"transport" json:"transport"`
	Exits           []RawUgreenConnectExit    `yaml:"exits" json:"exits"`
}

type RawUgreenConnectFlowL3 struct {
	Stack         string `yaml:"stack" json:"stack"`
	MTU           uint32 `yaml:"mtu" json:"mtu"`
	TCP           bool   `yaml:"tcp" json:"tcp"`
	UDP           bool   `yaml:"udp" json:"udp"`
	RawIPFallback bool   `yaml:"raw-ip-fallback" json:"raw-ip-fallback"`
}

type RawUgreenConnectTransport struct {
	Server   string `yaml:"server" json:"server"`
	Port     int    `yaml:"port" json:"port"`
	TunnelID int    `yaml:"tunnel-id" json:"tunnel-id"`
	LinkID   int    `yaml:"link-id" json:"link-id"`
}

type RawUgreenConnectExit struct {
	Code       string `yaml:"code" json:"code"`
	SN         string `yaml:"sn" json:"sn"`
	NEL        string `yaml:"nel" json:"nel"`
	RouteExt   uint8  `yaml:"route-ext" json:"route-ext"`
	RouteLabel uint32 `yaml:"route-label" json:"route-label"`
	Default    bool   `yaml:"default" json:"default"`
}

type UgreenConnectDataplane struct {
	SchemaVersion     int
	Mode              string
	Generation        uint64
	RequiredExitCodes []string
	FlowL3            flowl3.Config
	Transport         RawUgreenConnectTransport
	Exits             []flowl3.ExitTarget
	DefaultExit       string
}

func parseUgreenConnectDataplane(raw RawUgreenConnectDataplane) (*UgreenConnectDataplane, error) {
	mode := strings.ToLower(strings.TrimSpace(raw.Mode))
	if raw.SchemaVersion == 0 && mode == "" {
		return nil, nil
	}
	if raw.SchemaVersion != 1 {
		return nil, fmt.Errorf("ugreenconnect-dataplane unsupported schema-version %d", raw.SchemaVersion)
	}
	if mode != "raw_ip" && mode != "flow_over_l3" {
		return nil, fmt.Errorf("ugreenconnect-dataplane invalid mode %q", raw.Mode)
	}
	parsed := &UgreenConnectDataplane{
		SchemaVersion: raw.SchemaVersion,
		Mode:          mode,
		Generation:    raw.Generation,
		Transport:     raw.Transport,
	}
	if mode == "raw_ip" {
		return parsed, nil
	}
	if !flowl3.Available() {
		return nil, flowl3.ErrNotAvailable
	}
	if raw.Generation == 0 {
		return nil, fmt.Errorf("ugreenconnect-dataplane generation is required")
	}
	localIPv4, err := netip.ParsePrefix(strings.TrimSpace(raw.VNetIPv4))
	if err != nil {
		return nil, fmt.Errorf("ugreenconnect-dataplane parse vnet-ipv4: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(raw.FlowL3.Stack), "gvisor") {
		return nil, fmt.Errorf("ugreenconnect-dataplane flow-l3 stack must be gvisor")
	}
	if !raw.FlowL3.TCP && !raw.FlowL3.UDP {
		return nil, fmt.Errorf("ugreenconnect-dataplane flow-l3 must enable TCP or UDP")
	}
	parsed.FlowL3, err = flowl3.NormalizeConfig(flowl3.Config{LocalIPv4: localIPv4, MTU: raw.FlowL3.MTU})
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(raw.Transport.Server) == "" || raw.Transport.Port <= 0 || raw.Transport.TunnelID <= 0 || raw.Transport.LinkID <= 0 {
		return nil, fmt.Errorf("ugreenconnect-dataplane transport is incomplete")
	}
	requiredCodes := normalizeUgreenConnectExitCodes(raw.RequiredExitSet)
	if len(requiredCodes) == 0 {
		for _, exit := range raw.Exits {
			requiredCodes = append(requiredCodes, strings.ToUpper(strings.TrimSpace(exit.Code)))
		}
		requiredCodes = normalizeUgreenConnectExitCodes(requiredCodes)
	}
	if len(raw.Exits) == 0 && len(requiredCodes) > 0 {
		return nil, fmt.Errorf("ugreenconnect-dataplane required exits are not declared")
	}
	seenCodes := make(map[string]struct{}, len(raw.Exits))
	seenSNs := make(map[string]struct{}, len(raw.Exits))
	defaultCount := 0
	parsed.Exits = make([]flowl3.ExitTarget, 0, len(raw.Exits))
	for index, exit := range raw.Exits {
		code := strings.ToUpper(strings.TrimSpace(exit.Code))
		sn := strings.TrimSpace(exit.SN)
		nel := strings.TrimSpace(exit.NEL)
		if code == "" || sn == "" || nel == "" {
			return nil, fmt.Errorf("ugreenconnect-dataplane exits[%d] identity is incomplete", index)
		}
		if _, exists := seenCodes[code]; exists {
			return nil, fmt.Errorf("ugreenconnect-dataplane duplicate exit code %s", code)
		}
		if _, exists := seenSNs[sn]; exists {
			return nil, fmt.Errorf("ugreenconnect-dataplane duplicate exit SN %s", sn)
		}
		seenCodes[code] = struct{}{}
		seenSNs[sn] = struct{}{}
		if uint64(exit.RouteExt)<<32|uint64(exit.RouteLabel) == 0 {
			return nil, fmt.Errorf("ugreenconnect-dataplane exits[%d] route40 is empty", index)
		}
		if exit.Default {
			defaultCount++
			parsed.DefaultExit = code
		}
		parsed.Exits = append(parsed.Exits, flowl3.ExitTarget{
			Code: code, SN: sn, NEL: nel, RouteExt: exit.RouteExt, RouteLabel: exit.RouteLabel, Generation: raw.Generation,
		})
	}
	if defaultCount > 1 {
		return nil, fmt.Errorf("ugreenconnect-dataplane requires at most one default exit, got %d", defaultCount)
	}
	for _, code := range requiredCodes {
		if _, ok := seenCodes[code]; !ok {
			return nil, fmt.Errorf("ugreenconnect-dataplane required exit %s is not declared", code)
		}
	}
	parsed.RequiredExitCodes = requiredCodes
	return parsed, nil
}

func normalizeUgreenConnectExitCodes(codes []string) []string {
	seen := make(map[string]struct{}, len(codes))
	out := make([]string, 0, len(codes))
	for _, raw := range codes {
		code := strings.ToUpper(strings.TrimSpace(raw))
		if code == "" {
			continue
		}
		if _, ok := seen[code]; ok {
			continue
		}
		seen[code] = struct{}{}
		out = append(out, code)
	}
	return out
}

func validateUgreenConnectDataplaneProxies(spec *UgreenConnectDataplane, proxies map[string]C.Proxy) error {
	if spec == nil || spec.Mode != "flow_over_l3" {
		return nil
	}
	expected := make(map[string]flowl3.ExitTarget, len(spec.Exits))
	for _, target := range spec.Exits {
		expected[target.Code] = target
	}
	required := make(map[string]struct{}, len(spec.RequiredExitCodes))
	for _, code := range spec.RequiredExitCodes {
		required[code] = struct{}{}
	}
	if len(required) == 0 {
		for code := range expected {
			required[code] = struct{}{}
		}
	}
	matched := make(map[string]int, len(required))
	flowProxyCount := 0
	for name, proxy := range proxies {
		if proxy == nil {
			continue
		}
		adapter := proxy.Adapter()
		if wrapper, ok := adapter.(interface{ Outbound() C.ProxyAdapter }); ok {
			adapter = wrapper.Outbound()
		}
		descriptor, ok := adapter.(C.FlowAdapterDescriptor)
		if !ok {
			continue
		}
		flowProxyCount++
		info := descriptor.FlowAdapterInfo()
		if !descriptor.SupportsFlow() || info.PayloadMode != "flow_over_l3" {
			return fmt.Errorf("ugreenconnect-dataplane proxy %s is not in flow_over_l3 mode", name)
		}
		localIPv4, err := netip.ParsePrefix(strings.TrimSpace(info.LocalIPv4))
		if err != nil {
			return fmt.Errorf("ugreenconnect-dataplane proxy %s has invalid flow local address: %w", name, err)
		}
		localIPv4 = netip.PrefixFrom(localIPv4.Addr().Unmap(), localIPv4.Bits())
		if localIPv4 != spec.FlowL3.LocalIPv4 || info.MTU != spec.FlowL3.MTU {
			return fmt.Errorf("ugreenconnect-dataplane proxy %s flow config mismatch", name)
		}
		if !strings.EqualFold(strings.TrimSpace(info.Server), strings.TrimSpace(spec.Transport.Server)) ||
			info.Port != spec.Transport.Port || info.TunnelID != spec.Transport.TunnelID || info.LinkID != spec.Transport.LinkID {
			return fmt.Errorf("ugreenconnect-dataplane proxy %s transport mismatch", name)
		}
		code := strings.ToUpper(strings.TrimSpace(info.ExitCode))
		target, found := expected[code]
		if !found {
			return fmt.Errorf("ugreenconnect-dataplane proxy %s references unknown exit %q", name, code)
		}
		if _, ok := required[code]; !ok {
			return fmt.Errorf("ugreenconnect-dataplane proxy %s references exit %q outside required-exit-set", name, code)
		}
		if strings.TrimSpace(info.ExitSN) != target.SN || strings.TrimSpace(info.ExitNEL) != target.NEL ||
			info.RouteExt != target.RouteExt || info.RouteLabel != target.RouteLabel || info.Generation != target.Generation {
			return fmt.Errorf("ugreenconnect-dataplane proxy %s exit %s does not match generation contract", name, code)
		}
		if !info.StrictTarget {
			return fmt.Errorf("ugreenconnect-dataplane proxy %s exit %s is not strict", name, code)
		}
		matched[code]++
	}
	if len(required) == 0 {
		if flowProxyCount != 0 {
			return fmt.Errorf("ugreenconnect-dataplane has Flow proxies but no required exits")
		}
		return nil
	}
	if flowProxyCount == 0 {
		return fmt.Errorf("ugreenconnect-dataplane has no Flow adapter proxies")
	}
	for code := range required {
		if matched[code] == 0 {
			return fmt.Errorf("ugreenconnect-dataplane exit %s has no Flow adapter proxy", code)
		}
	}
	return nil
}
