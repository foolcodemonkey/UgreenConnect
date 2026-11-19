package main

import (
	"context"
	"fmt"
	"net/netip"
	"sort"
	"strings"
)

func normalizeGLXDataPayloadMode(raw string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(raw))
	if mode == "" {
		mode = "raw_ip"
	}
	switch mode {
	case "raw_ip", "flow_over_l3":
		return mode, nil
	default:
		return "", fmt.Errorf("invalid glx-data-payload-mode: %s (allowed: raw_ip, flow_over_l3)", mode)
	}
}

func validateFlowL3TransportLinks(mode string, links []ncLink) error {
	if mode != "flow_over_l3" {
		return nil
	}
	if len(links) != 1 {
		return fmt.Errorf("flow_over_l3 requires exactly one physical NC transport, got %d", len(links))
	}
	return nil
}

func bindFlowL3ExitRoutes(targets []accExitTarget, lookup func(string) (accRouteState, bool)) ([]accExitTarget, error) {
	if len(targets) == 0 {
		return nil, fmt.Errorf("flow_over_l3 requires at least one exit target")
	}
	if lookup == nil {
		return nil, fmt.Errorf("flow_over_l3 route lookup is unavailable")
	}
	bound := append([]accExitTarget(nil), targets...)
	for i := range bound {
		state, ok := lookup(strings.TrimSpace(bound[i].SN))
		if !ok || state.Status != string(routeReadyOK) || state.Route40 == 0 || state.Route40 == 0xffffffffff {
			reason := "route not prewarmed"
			if ok && strings.TrimSpace(state.Error) != "" {
				reason = strings.TrimSpace(state.Error)
			}
			return nil, &routePendingError{Reason: fmt.Sprintf("flow_over_l3 exit %s sn=%s unavailable: %s", bound[i].Code, bound[i].SN, reason)}
		}
		bound[i].NEL = strings.TrimSpace(state.NEL)
		derivedRoute40, validNEL := nelAddrToRouteLabel(bound[i].NEL)
		if !validNEL || derivedRoute40 != state.Route40 {
			return nil, &routePendingError{Reason: fmt.Sprintf("flow_over_l3 exit %s sn=%s has inconsistent NEL/route40", bound[i].Code, bound[i].SN)}
		}
		bound[i].Route40 = state.Route40 & 0xffffffffff
		bound[i].RouteExt = uint8((bound[i].Route40 >> 32) & 0xff)
		bound[i].RouteLabel = uint32(bound[i].Route40 & 0xffffffff)
		bound[i].RouteSource = strings.TrimSpace(state.RouteSource)
		if bound[i].NEL == "" {
			return nil, fmt.Errorf("flow_over_l3 exit %s sn=%s has empty NEL", bound[i].Code, bound[i].SN)
		}
	}
	return bound, nil
}

// ensureFlowL3ExitRoutes turns a missing route record into an explicit pending
// condition and actively retries the missing SNs. A route that is present in
// the persisted cache is only accepted when the current route-state registry
// also reports it as ready; this keeps config rendering from racing the ACC
// control-plane update.
func (s *supervisor) ensureFlowL3ExitRoutes(ctx context.Context, targets []accExitTarget) error {
	if len(targets) == 0 {
		return nil
	}
	if s == nil || s.routeResolver == nil {
		return &routePendingError{Reason: "flow_over_l3 route resolver unavailable"}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	missing := make(map[string]string)
	for _, target := range targets {
		sn := strings.TrimSpace(target.SN)
		if sn == "" {
			missing[sn] = fmt.Sprintf("exit %s has empty SN", strings.TrimSpace(target.Code))
			continue
		}
		state, ok := s.routeResolver.lookupACCDeviceRouteState(sn)
		if ok && state.Status == string(routeReadyOK) && strings.TrimSpace(state.NEL) != "" && state.Route40 != 0 && state.Route40 != 0xffffffffff {
			derivedRoute40, validNEL := nelAddrToRouteLabel(strings.TrimSpace(state.NEL))
			if validNEL && derivedRoute40 == state.Route40 {
				continue
			}
			missing[sn] = fmt.Sprintf("exit %s: NEL/route40 mismatch", strings.TrimSpace(target.Code))
			continue
		}
		reason := "route not prewarmed"
		if ok && strings.TrimSpace(state.Error) != "" {
			reason = strings.TrimSpace(state.Error)
		}
		missing[sn] = fmt.Sprintf("exit %s: %s", strings.TrimSpace(target.Code), reason)
	}
	if len(missing) == 0 {
		return nil
	}

	// A fresh device snapshot often makes the missing NEL available. Querying
	// is throttled inside routeResolver, so this is safe when several exits are
	// pending at the same time.
	if err := s.routeResolver.triggerMQTTQueryDevices(ctx); err != nil {
		hostDebugf("flow exit route prewarm query pending: %v", err)
	}
	snsByGroup := make(map[string]string, len(missing))
	for _, target := range targets {
		sn := strings.TrimSpace(target.SN)
		if _, ok := missing[sn]; ok && sn != "" {
			snsByGroup[sn] = normalizeExitCode(target.Code)
		}
	}
	_, unresolved := resolveACCExitTargetsConcurrently(ctx, snsByGroup, s.resolveEdgeAccTarget)
	if len(unresolved) > 0 {
		parts := make([]string, 0, len(unresolved))
		for _, item := range unresolved {
			parts = append(parts, fmt.Sprintf("%s(%s): %s", item.Group, item.SN, item.Reason))
		}
		sort.Strings(parts)
		return &routePendingError{Reason: "required exit routes pending: " + strings.Join(parts, "; ")}
	}
	if _, err := bindFlowL3ExitRoutes(targets, s.routeResolver.lookupACCDeviceRouteState); err != nil {
		return err
	}
	return nil
}

func normalizeUniqueExitCodes(codes []string) []string {
	seen := make(map[string]struct{}, len(codes))
	out := make([]string, 0, len(codes))
	for _, raw := range codes {
		code := normalizeExitCode(raw)
		if code == "" || code == "UNKNOWN" {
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

func exitCodeSet(codes []string) map[string]struct{} {
	set := make(map[string]struct{}, len(codes))
	for _, code := range normalizeUniqueExitCodes(codes) {
		set[code] = struct{}{}
	}
	return set
}

func selectACCExitTargets(targets []accExitTarget, requiredCodes []string) ([]accExitTarget, error) {
	requiredCodes = normalizeUniqueExitCodes(requiredCodes)
	if len(requiredCodes) == 0 {
		return nil, nil
	}
	byCode := make(map[string]accExitTarget, len(targets))
	for _, target := range targets {
		byCode[normalizeExitCode(target.Code)] = target
	}
	selected := make([]accExitTarget, 0, len(requiredCodes))
	for _, code := range requiredCodes {
		target, ok := byCode[code]
		if !ok {
			return nil, &routePendingError{Reason: fmt.Sprintf("required exit %s is not present in ACC catalog", code)}
		}
		selected = append(selected, target)
	}
	return selected, nil
}

func mergeBoundACCExitTargets(all, bound []accExitTarget) []accExitTarget {
	byCode := make(map[string]accExitTarget, len(bound))
	for _, target := range bound {
		byCode[normalizeExitCode(target.Code)] = target
	}
	out := append([]accExitTarget(nil), all...)
	for i := range out {
		if target, ok := byCode[normalizeExitCode(out[i].Code)]; ok {
			out[i] = target
		}
	}
	return out
}

func appendGLXFlowL3ProxyOptions(builder *strings.Builder, rawMode, localAddress string, mtu uint32, target accExitTarget) error {
	mode, err := normalizeGLXDataPayloadMode(rawMode)
	if err != nil {
		return err
	}
	builder.WriteString(fmt.Sprintf("    glx-data-payload-mode: %s\n", mode))
	if mode == "raw_ip" {
		return nil
	}

	localAddress = strings.TrimSpace(localAddress)
	if !strings.Contains(localAddress, "/") {
		localAddress += "/32"
	}
	prefix, err := netip.ParsePrefix(localAddress)
	if err != nil || !prefix.Addr().Is4() || prefix.Bits() != 32 {
		return fmt.Errorf("flow_over_l3 requires an IPv4 /32 local address: %q", localAddress)
	}
	if mtu == 0 {
		mtu = 1400
	}
	if strings.TrimSpace(target.Code) == "" || strings.TrimSpace(target.SN) == "" || strings.TrimSpace(target.NEL) == "" || target.Generation == 0 {
		return fmt.Errorf("flow_over_l3 target identity is incomplete: %+v", target)
	}
	if target.Route40 == 0 {
		target.Route40 = uint64(target.RouteExt)<<32 | uint64(target.RouteLabel)
	}
	if target.Route40 == 0 || target.Route40 == 0xffffffffff {
		return fmt.Errorf("flow_over_l3 target route is unavailable: exit=%s sn=%s", target.Code, target.SN)
	}
	builder.WriteString(fmt.Sprintf("    flow-l3-local-address: %q\n", prefix.String()))
	builder.WriteString(fmt.Sprintf("    flow-l3-mtu: %d\n", mtu))
	builder.WriteString(fmt.Sprintf("    target-exit-code: %q\n", strings.TrimSpace(target.Code)))
	builder.WriteString(fmt.Sprintf("    target-exit-sn: %q\n", strings.TrimSpace(target.SN)))
	builder.WriteString(fmt.Sprintf("    target-nel: %q\n", strings.TrimSpace(target.NEL)))
	builder.WriteString(fmt.Sprintf("    target-route-ext: %d\n", target.RouteExt))
	builder.WriteString(fmt.Sprintf("    target-route-label: %d\n", target.RouteLabel))
	builder.WriteString(fmt.Sprintf("    target-generation: %d\n", target.Generation))
	return nil
}

func appendUgreenConnectDataplaneYAML(builder *strings.Builder, generation uint64, localAddress string, mtu uint32, transport ncLink, targets []accExitTarget) error {
	return appendUgreenConnectDataplaneYAMLWithRequired(builder, generation, localAddress, mtu, transport, targets, nil)
}

func appendUgreenConnectDataplaneYAMLWithRequired(builder *strings.Builder, generation uint64, localAddress string, mtu uint32, transport ncLink, targets []accExitTarget, requiredCodes []string) error {
	if generation == 0 {
		return fmt.Errorf("flow_over_l3 dataplane generation is required")
	}
	localAddress = strings.TrimSpace(localAddress)
	if !strings.Contains(localAddress, "/") {
		localAddress += "/32"
	}
	prefix, err := netip.ParsePrefix(localAddress)
	if err != nil || !prefix.Addr().Is4() || prefix.Bits() != 32 {
		return fmt.Errorf("flow_over_l3 dataplane requires an IPv4 /32: %q", localAddress)
	}
	if strings.TrimSpace(transport.RemoteIP) == "" || transport.RemotePort <= 0 || transport.TunnelID <= 0 || transport.LinkID <= 0 {
		return fmt.Errorf("flow_over_l3 dataplane transport is incomplete")
	}
	if len(requiredCodes) == 0 {
		requiredCodes = make([]string, 0, len(targets))
		for _, target := range targets {
			requiredCodes = append(requiredCodes, normalizeExitCode(target.Code))
		}
	}
	requiredCodes = normalizeUniqueExitCodes(requiredCodes)
	requiredSet := make(map[string]struct{}, len(requiredCodes))
	for _, code := range requiredCodes {
		requiredSet[code] = struct{}{}
	}
	if mtu == 0 {
		mtu = 1400
	}

	builder.WriteString("ugreenconnect-dataplane:\n")
	builder.WriteString("  schema-version: 1\n")
	builder.WriteString("  mode: flow_over_l3\n")
	builder.WriteString(fmt.Sprintf("  generation: %d\n", generation))
	builder.WriteString("  required-exit-set:\n")
	for _, code := range requiredCodes {
		builder.WriteString(fmt.Sprintf("    - %q\n", code))
	}
	builder.WriteString(fmt.Sprintf("  vnet-ipv4: %q\n", prefix.String()))
	builder.WriteString("  flow-l3:\n")
	builder.WriteString("    stack: gvisor\n")
	builder.WriteString(fmt.Sprintf("    mtu: %d\n", mtu))
	builder.WriteString("    tcp: true\n")
	builder.WriteString("    udp: true\n")
	builder.WriteString("    raw-ip-fallback: true\n")
	builder.WriteString("  transport:\n")
	builder.WriteString(fmt.Sprintf("    server: %q\n", strings.TrimSpace(transport.RemoteIP)))
	builder.WriteString(fmt.Sprintf("    port: %d\n", transport.RemotePort))
	builder.WriteString(fmt.Sprintf("    tunnel-id: %d\n", transport.TunnelID))
	builder.WriteString(fmt.Sprintf("    link-id: %d\n", transport.LinkID))
	if len(requiredCodes) == 0 {
		builder.WriteString("  exits: []\n")
		return nil
	}
	builder.WriteString("  exits:\n")
	defaultCount := 0
	seenCodes := make(map[string]struct{}, len(requiredCodes))
	for _, target := range targets {
		if _, ok := requiredSet[normalizeExitCode(target.Code)]; !ok {
			continue
		}
		seenCodes[normalizeExitCode(target.Code)] = struct{}{}
		if target.Generation != generation || strings.TrimSpace(target.Code) == "" || strings.TrimSpace(target.SN) == "" || strings.TrimSpace(target.NEL) == "" {
			return fmt.Errorf("flow_over_l3 dataplane target is inconsistent: %+v", target)
		}
		route40 := uint64(target.RouteExt)<<32 | uint64(target.RouteLabel)
		if route40 == 0 || route40 == 0xffffffffff {
			return fmt.Errorf("flow_over_l3 dataplane target route is invalid: %+v", target)
		}
		if target.IsDefault {
			defaultCount++
		}
		builder.WriteString(fmt.Sprintf("    - code: %q\n", strings.TrimSpace(target.Code)))
		builder.WriteString(fmt.Sprintf("      sn: %q\n", strings.TrimSpace(target.SN)))
		builder.WriteString(fmt.Sprintf("      nel: %q\n", strings.TrimSpace(target.NEL)))
		builder.WriteString(fmt.Sprintf("      route-ext: %d\n", target.RouteExt))
		builder.WriteString(fmt.Sprintf("      route-label: %d\n", target.RouteLabel))
		builder.WriteString(fmt.Sprintf("      default: %t\n", target.IsDefault))
	}
	if len(seenCodes) != len(requiredCodes) {
		return fmt.Errorf("flow_over_l3 dataplane required exit set does not match targets")
	}
	if defaultCount > 1 {
		return fmt.Errorf("flow_over_l3 dataplane requires at most one default exit, got %d", defaultCount)
	}
	return nil
}
