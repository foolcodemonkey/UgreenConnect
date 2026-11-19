package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	runtimecontract "github.com/oceanbluecloud/UgreenConnect/runtime-contract"
)

const dataplaneSpecFileName = runtimecontract.DataplaneSpecFileName

const (
	androidVPNSessionName     = "UgreenConnect"
	androidVPNIPv4Address     = "198.18.0.1"
	androidVPNPortalIPv4      = "198.18.0.2"
	androidVPNIPv4Prefix      = 30
	androidVPNVNetIPv4Prefix  = 32
	androidVPNMTU             = 1400
	androidVPNStack           = "system"
	androidVPNAccessMode      = "disallow"
	androidProtectSocketName  = "ugreenconnect_vpn_protect"
	androidOwnerUIDSocketName = "ugreenconnect_vpn_owner_uid"
)

var (
	androidUpstreamDNSServers = []string{
		"223.5.5.5",
		"119.29.29.29",
	}
	androidTUNDNSHijack = []string{"any:53"}
)

type dataplaneSpec = runtimecontract.DataplaneSpec
type dataplaneRuntimeConfig = runtimecontract.DataplaneRuntimeConfig
type dataplaneVPNSpec = runtimecontract.DataplaneVPNSpec
type dataplaneRouteSpec = runtimecontract.DataplaneRouteSpec
type dataplaneTunAttachSpec = runtimecontract.DataplaneTunAttachSpec

func dataplaneSpecPath(runtimeDir string) string {
	return filepath.Join(runtimeDir, dataplaneSpecFileName)
}

func cloneStringSlice(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, len(values))
	copy(out, values)
	return out
}

func cloneRouteSpecs(values []dataplaneRouteSpec) []dataplaneRouteSpec {
	if len(values) == 0 {
		return nil
	}
	out := make([]dataplaneRouteSpec, len(values))
	copy(out, values)
	return out
}

func normalizeDataplaneDNSServers(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, one := range values {
		value := strings.TrimSpace(one)
		if value == "" || value == "0.0.0.0" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func defaultDataplaneUpstreamDNSServers() []string {
	if runtime.GOOS == "windows" {
		return []string{"system"}
	}
	return cloneStringSlice(androidUpstreamDNSServers)
}

func dataplaneUpstreamDNSServersFromPayload(payload map[string]any) []string {
	return defaultDataplaneUpstreamDNSServers()
}

func extractRuntimeDNSOverride(payload map[string]any) (runtimeDNSOverride, bool) {
	return runtimeDNSOverride{}, false
}

func applyRuntimeDNSOverrideFromValue(override *runtimeDNSOverride, raw any) {
	if override == nil {
		return
	}
	values := extractRuntimeDNSValueList(raw)
	if len(values) == 0 {
		return
	}
	if override.Master == "" {
		override.Master = values[0]
	}
	if override.Standby == "" {
		if len(values) > 1 {
			override.Standby = values[1]
		} else {
			override.Standby = values[0]
		}
	}
}

func extractRuntimeDNSValueList(raw any) []string {
	switch vv := raw.(type) {
	case []any:
		out := make([]string, 0, len(vv))
		for _, item := range vv {
			text, ok := stringifyPolicyScalar(item)
			if !ok {
				continue
			}
			text = strings.TrimSpace(text)
			if text == "" {
				continue
			}
			out = append(out, text)
		}
		return out
	case []string:
		return cloneStringSlice(vv)
	case string:
		text := strings.TrimSpace(vv)
		if text == "" {
			return nil
		}
		return []string{text}
	default:
		return nil
	}
}

func buildAndroidVPNRoutes(dnsServers []string) []dataplaneRouteSpec {
	routes := []dataplaneRouteSpec{{Address: "0.0.0.0", PrefixLength: 0}}
	if len(dnsServers) == 0 {
		return routes
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(dnsServers[0]))
	if err != nil || !addr.IsValid() {
		return routes
	}
	prefix := 32
	if addr.Is6() {
		prefix = 128
	}
	routes = append(routes, dataplaneRouteSpec{
		Address:      addr.String(),
		PrefixLength: prefix,
	})
	return routes
}

func dataplaneAdvertisedDNSServers(spec dataplaneSpec) []string {
	servers := normalizeDataplaneDNSServers(spec.VpnSpec.DNSServers)
	if len(servers) == 0 {
		servers = normalizeDataplaneDNSServers(spec.TunAttachSpec.DNS)
	}
	if len(servers) == 0 {
		servers = []string{dataplaneVirtualDNSAddress(spec)}
	}
	return servers
}

func dataplaneUpstreamDNSServers(spec dataplaneSpec) []string {
	servers := normalizeDataplaneDNSServers(spec.RuntimeConfig.UpstreamDNSServers)
	if len(servers) == 0 {
		servers = defaultDataplaneUpstreamDNSServers()
	}
	return servers
}

func dataplanePrimaryAndFallbackDNS(spec dataplaneSpec) (string, string) {
	servers := dataplaneUpstreamDNSServers(spec)
	primary := servers[0]
	fallback := primary
	if len(servers) > 1 {
		fallback = servers[1]
	}
	return primary, fallback
}

func dataplaneVirtualDNSAddress(spec dataplaneSpec) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(dataplaneTunIPv4Address(spec)))
	if err == nil && addr.IsValid() && addr.Is4() {
		next := addr.Next()
		if next.IsValid() && next.Is4() {
			return next.String()
		}
	}
	if value := strings.TrimSpace(spec.TunAttachSpec.Portal); value != "" {
		return value
	}
	return androidVPNPortalIPv4
}

func dataplaneTunIPv4Address(spec dataplaneSpec) string {
	if value := strings.TrimSpace(spec.VpnSpec.IPv4Address); value != "" {
		return value
	}
	if value := strings.TrimSpace(spec.TunAttachSpec.Gateway); value != "" {
		return value
	}
	return androidVPNIPv4Address
}

func dataplaneTunIPv4Prefix(spec dataplaneSpec) int {
	if spec.VpnSpec.IPv4PrefixLength > 0 {
		return spec.VpnSpec.IPv4PrefixLength
	}
	return androidVPNIPv4Prefix
}

func dataplaneTunMTU(spec dataplaneSpec) int {
	if spec.VpnSpec.MTU > 0 {
		return spec.VpnSpec.MTU
	}
	return androidVPNMTU
}

func dataplaneTunStack(spec dataplaneSpec) string {
	if value := strings.TrimSpace(spec.TunAttachSpec.Stack); value != "" {
		return value
	}
	return androidVPNStack
}

func dataplaneTunHijackDNS(spec dataplaneSpec) []string {
	if len(spec.TunAttachSpec.HijackDNS) == 0 {
		return cloneStringSlice(androidTUNDNSHijack)
	}
	return cloneStringSlice(spec.TunAttachSpec.HijackDNS)
}

func defaultAndroidVPNSpec() dataplaneVPNSpec {
	spec := dataplaneVPNSpec{
		SessionName:       androidVPNSessionName,
		MTU:               androidVPNMTU,
		IPv4Address:       androidVPNIPv4Address,
		IPv4PrefixLength:  androidVPNIPv4Prefix,
		Routes:            buildAndroidVPNRoutes([]string{androidVPNPortalIPv4}),
		DNSServers:        []string{androidVPNPortalIPv4},
		AllowIPv6:         false,
		AllowBypass:       false,
		AccessControlMode: androidVPNAccessMode,
		Metered:           false,
		Blocking:          false,
	}
	return spec
}

func defaultAndroidTunAttachSpec() dataplaneTunAttachSpec {
	return dataplaneTunAttachSpec{
		FileDescriptor:           0,
		Stack:                    androidVPNStack,
		Gateway:                  androidVPNIPv4Address,
		Portal:                   androidVPNPortalIPv4,
		DNS:                      []string{androidVPNPortalIPv4},
		HijackDNS:                cloneStringSlice(androidTUNDNSHijack),
		AllowIPv6:                false,
		MarkSocketCapability:     runtime.GOOS == "android",
		QuerySocketUIDCapability: runtime.GOOS == "android",
		ProtectSocketName:        androidProtectSocketName,
		QuerySocketUIDSocketName: androidOwnerUIDSocketName,
	}
}

func dataplaneLocalVNetIdentity(s *supervisor) (gateway string, prefix int, portal string, ok bool) {
	if s == nil {
		return "", 0, "", false
	}
	_, addr, ok := s.localVNetTUNAddressFromMemory()
	if !ok || !addr.IsValid() || !addr.Is4() {
		return "", 0, "", false
	}
	next := addr.Next()
	if !next.IsValid() || !next.Is4() {
		return "", 0, "", false
	}
	return addr.String(), androidVPNVNetIPv4Prefix, next.String(), true
}

func (s *supervisor) localVNetTUNAddressFromMemory() (string, netip.Addr, bool) {
	if s == nil || s.routeResolver == nil {
		return "", netip.Addr{}, false
	}
	s.routeResolver.vnetMu.RLock()
	vnetCfg := s.routeResolver.vnetConfig
	s.routeResolver.vnetMu.RUnlock()
	if raw, addr, ok := parseVNetIPLiteral(vnetCfg.VNetIP); ok {
		return raw, addr, true
	}

	s.routeResolver.accMu.RLock()
	accCfg := s.routeResolver.accConfig
	s.routeResolver.accMu.RUnlock()
	if accCfg.VnetIP != nil {
		if raw, addr, ok := parseVNetIPLiteral(accCfg.VnetIP.VNetIP); ok {
			return raw, addr, true
		}
	}
	return "", netip.Addr{}, false
}

func (s *supervisor) currentRuntimeDNSServersLocked(payload map[string]any) []string {
	return dataplaneUpstreamDNSServersFromPayload(payload)
}

func (s *supervisor) buildDataplaneSpecLockedForPayload(payload map[string]any) dataplaneSpec {
	_, routeReady, attachMode, _ := s.androidTunAttachStatusLocked()
	upstreamDNSServers := s.currentRuntimeDNSServersLocked(payload)
	version := s.connUpdatedAt.UnixNano()
	var nativeBridgeAttached bool
	if runtime.GOOS == "android" {
		if bridgeStatus, ok := readAndroidCoreTunBridgeStatus(s.cfg.runtimeDir); ok {
			nativeBridgeAttached = bridgeStatus.Attached
			if bridgeStatus.Attached {
				if bridgeStatus.Version > 0 {
					version = bridgeStatus.Version
				}
			}
		}
	}
	spec := dataplaneSpec{
		Version: version,
		RuntimeConfig: dataplaneRuntimeConfig{
			ControllerMeta: map[string]any{
				"state":                s.connState,
				"errorCode":            s.connErrorCode,
				"errorMessage":         s.connError,
				"androidTunAttachMode": attachMode,
				// nativeBridgeAttached reflects Core's physical TUN state independently of
				// Host control-plane state. Consumers should use this field to distinguish
				// "data is flowing" from "Host finished connecting".
				"nativeBridgeAttached": nativeBridgeAttached,
			},
			AccelerationReady:  s.lastPushConfig != nil && hasSaseLinks(s.lastPushConfig),
			RouteTableReady:    routeReady,
			LastPushConfigType: s.lastPushConfigType,
			LastNEL:            strings.TrimSpace(s.lastNELRaw),
			ConfigPath:         s.cfg.configPath,
			UpstreamDNSServers: cloneStringSlice(upstreamDNSServers),
		},
		VpnSpec:       defaultAndroidVPNSpec(),
		TunAttachSpec: defaultAndroidTunAttachSpec(),
	}
	if routeReady {
		if gateway, prefix, portal, ok := dataplaneLocalVNetIdentity(s); ok {
			spec.VpnSpec.IPv4Address = gateway
			spec.VpnSpec.IPv4PrefixLength = prefix
			spec.TunAttachSpec.Gateway = gateway
			spec.TunAttachSpec.Portal = portal
			spec.TunAttachSpec.DNS = []string{portal}
		}
	} else if nativeBridgeAttached && s.lastAttachedDataplaneSpec != nil {
		// Bridge is physically attached but Host control-plane is still in an intermediate
		// state (e.g. FETCHING_LINKS after MQTT reconnect). Preserve the VpnSpec and
		// TunAttachSpec from the last time we wrote a fully-ready spec so that VpnService
		// can still re-establish TUN with correct params on reconnect.
		spec.VpnSpec = s.lastAttachedDataplaneSpec.VpnSpec
		spec.TunAttachSpec = s.lastAttachedDataplaneSpec.TunAttachSpec
	}
	virtualDNS := dataplaneVirtualDNSAddress(spec)
	spec.VpnSpec.DNSServers = []string{virtualDNS}
	spec.VpnSpec.Routes = buildAndroidVPNRoutes(spec.VpnSpec.DNSServers)
	spec.TunAttachSpec.Portal = virtualDNS
	spec.TunAttachSpec.DNS = []string{virtualDNS}
	spec.TunAttachSpec.Gateway = spec.VpnSpec.IPv4Address
	if spec.Version == 0 {
		spec.Version = timeNowUnixNano()
	}
	spec.Hash = dataplaneTunIdentityHash(spec)
	return spec
}

func dataplaneTunIdentityHash(spec dataplaneSpec) string {
	sumPayload := struct {
		VpnSpec       dataplaneVPNSpec       `json:"vpnSpec"`
		TunAttachSpec dataplaneTunAttachSpec `json:"tunAttachSpec"`
	}{
		VpnSpec:       spec.VpnSpec,
		TunAttachSpec: spec.TunAttachSpec,
	}
	raw, _ := json.Marshal(sumPayload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (s *supervisor) buildDataplaneSpecLocked() dataplaneSpec {
	return s.buildDataplaneSpecLockedForPayload(s.lastPushConfig)
}

func (s *supervisor) currentDataplaneSpec() dataplaneSpec {
	s.mu.Lock()
	defer s.mu.Unlock()
	spec := s.buildDataplaneSpecLocked()
	if spec.Version == 0 {
		spec.Version = timeNowUnixNano()
	}
	return spec
}

func (s *supervisor) currentDataplaneSpecForPayload(payload map[string]any) dataplaneSpec {
	s.mu.Lock()
	defer s.mu.Unlock()
	spec := s.buildDataplaneSpecLockedForPayload(payload)
	if spec.Version == 0 {
		spec.Version = timeNowUnixNano()
	}
	return spec
}

func (s *supervisor) writeDataplaneSpecSnapshot() {
	if runtime.GOOS != "android" || strings.TrimSpace(s.cfg.runtimeDir) == "" {
		return
	}
	spec := s.currentDataplaneSpec()
	raw, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(dataplaneSpecPath(s.cfg.runtimeDir), raw, 0o644)
}

func (s *supervisor) rememberAttachedDataplaneSpec(spec dataplaneSpec) {
	if strings.TrimSpace(spec.Hash) == "" {
		spec.Hash = dataplaneTunIdentityHash(spec)
	}
	s.mu.Lock()
	specCopy := spec
	s.lastAttachedDataplaneSpec = &specCopy
	s.mu.Unlock()
}

func (s *supervisor) rememberAttachedDataplaneSpecJSON(specJSON string) {
	var spec dataplaneSpec
	if err := json.Unmarshal([]byte(strings.TrimSpace(specJSON)), &spec); err != nil {
		hostWarnf("remember attached dataplane spec failed: %v", err)
		return
	}
	s.rememberAttachedDataplaneSpec(spec)
}

func timeNowUnixNano() int64 {
	return time.Now().UnixNano()
}
