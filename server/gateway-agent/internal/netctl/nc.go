package netctl

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"ugreen-connect/gateway-agent/internal/state"
)

const (
	WGClientInterface = "wg0"
	WGDefaultMTU      = 1280
)

type NCReconciler struct {
	runner     Runner
	keyPath    string
	knownPeers map[string]string // clientPublicKey -> clientAddress
	baseInit   bool
}

func NewNCReconciler(runner Runner, keyPath string) *NCReconciler {
	return &NCReconciler{
		runner:     runner,
		keyPath:    keyPath,
		knownPeers: map[string]string{},
	}
}

func (n *NCReconciler) Reconcile(wgPrivateKey string, cfg state.AgentConfig) error {
	if err := n.ensureBaseNetworking(wgPrivateKey, cfg); err != nil {
		return err
	}
	if err := n.reconcileClientPeers(cfg.Peers); err != nil {
		return err
	}
	if err := n.reconcileExitsAndPolicyRouting(cfg.Exits); err != nil {
		return err
	}
	if err := n.reconcileTrafficControl(cfg.Exits, cfg.Peers); err != nil {
		return err
	}
	return nil
}

func (n *NCReconciler) ensureBaseNetworking(wgPrivateKey string, cfg state.AgentConfig) error {
	if err := n.runner.WriteKeyFile(n.keyPath, wgPrivateKey); err != nil {
		return err
	}
	if !n.baseInit {
		_, _ = n.runner.Run("sysctl", "-w", "net.ipv4.ip_forward=1")
		// Clamp TCP MSS to PMTU across double WireGuard encapsulation.
		if _, err := n.runner.Run("iptables", "-t", "mangle", "-C", "FORWARD", "-p", "tcp", "--tcp-flags", "SYN,RST", "SYN", "-j", "TCPMSS", "--clamp-mss-to-pmtu"); err != nil {
			_, _ = n.runner.Run("iptables", "-t", "mangle", "-A", "FORWARD", "-p", "tcp", "--tcp-flags", "SYN,RST", "SYN", "-j", "TCPMSS", "--clamp-mss-to-pmtu")
		}
		// Create wg0 if not already present (never delete/recreate wg0 to avoid dropping active streams).
		if _, err := n.runner.Run("ip", "link", "show", WGClientInterface); err != nil {
			if _, err := n.runner.Run("ip", "link", "add", WGClientInterface, "type", "wireguard"); err != nil {
				return err
			}
		}
		port := cfg.WGListenPort
		if port <= 0 {
			port = 51820
		}
		if _, err := n.runner.Run("wg", "set", WGClientInterface, "private-key", n.keyPath, "listen-port", strconv.Itoa(port)); err != nil {
			return err
		}
		if _, err := n.runner.Run("ip", "link", "set", "dev", WGClientInterface, "mtu", strconv.Itoa(WGDefaultMTU), "up"); err != nil {
			return err
		}
		// Seed currently configured peers from kernel so restarts don't miss stale peers.
		if out, err := n.runner.Run("wg", "show", WGClientInterface, "peers"); err == nil {
			for _, line := range strings.Split(out, "\n") {
				pk := strings.TrimSpace(line)
				if pk != "" {
					n.knownPeers[pk] = ""
				}
			}
		}
		n.baseInit = true
	}

	// Ensure wg0 holds the .1 gateway IP for every active exit /24 subnet.
	for _, ex := range cfg.Exits {
		gwCIDR, err := subnetGatewayCIDR(ex.SubnetCIDR)
		if err != nil {
			continue
		}
		_, _ = n.runner.Run("ip", "addr", "replace", gwCIDR, "dev", WGClientInterface)
	}
	return nil
}

// reconcileClientPeers performs zero-disruption incremental wg set updates.
func (n *NCReconciler) reconcileClientPeers(desired []state.AgentPeer) error {
	desiredMap := make(map[string]string, len(desired))
	for _, p := range desired {
		if strings.TrimSpace(p.ClientPublicKey) == "" || strings.TrimSpace(p.ClientAddress) == "" {
			continue
		}
		desiredMap[p.ClientPublicKey] = p.ClientAddress
	}

	// Remove peers no longer in desired state (kicked/revoked users).
	for pub := range n.knownPeers {
		if _, ok := desiredMap[pub]; !ok {
			if _, err := n.runner.Run("wg", "set", WGClientInterface, "peer", pub, "remove"); err != nil {
				return err
			}
			delete(n.knownPeers, pub)
		}
	}

	// Add or update new/changed peers without touching existing active peers.
	for pub, addr := range desiredMap {
		if existingAddr, ok := n.knownPeers[pub]; ok && existingAddr == addr {
			continue
		}
		if _, err := n.runner.Run("wg", "set", WGClientInterface, "peer", pub, "allowed-ips", addr); err != nil {
			return err
		}
		n.knownPeers[pub] = addr
	}
	return nil
}

func (n *NCReconciler) reconcileExitsAndPolicyRouting(exits []state.AgentNCExit) error {
	for _, ex := range exits {
		if strings.TrimSpace(ex.ExitPublicKey) == "" || strings.TrimSpace(ex.ExitEndpoint) == "" {
			continue
		}
		iface := fmt.Sprintf("wg-exit-%d", ex.ExitID)
		tableID := strconv.FormatInt(100+ex.ExitID, 10)

		if _, err := n.runner.Run("ip", "link", "show", iface); err != nil {
			if _, err := n.runner.Run("ip", "link", "add", iface, "type", "wireguard"); err != nil {
				return err
			}
		}
		if _, err := n.runner.Run("wg", "set", iface, "private-key", n.keyPath,
			"peer", ex.ExitPublicKey,
			"endpoint", ex.ExitEndpoint,
			"allowed-ips", "0.0.0.0/0",
			"persistent-keepalive", "25",
		); err != nil {
			return err
		}
		if ex.TunnelLocalIP != "" {
			_, _ = n.runner.Run("ip", "addr", "replace", ex.TunnelLocalIP, "dev", iface)
		}
		if _, err := n.runner.Run("ip", "link", "set", "dev", iface, "mtu", strconv.Itoa(WGDefaultMTU), "up"); err != nil {
			return err
		}
		if _, err := n.runner.Run("ip", "route", "replace", "default", "dev", iface, "table", tableID); err != nil {
			return err
		}
		// Idempotent policy routing rule: route exit's /24 subnet to dedicated exit table.
		ruleOut, _ := n.runner.Run("ip", "rule", "show")
		if !strings.Contains(ruleOut, fmt.Sprintf("from %s lookup %s", ex.SubnetCIDR, tableID)) {
			_, _ = n.runner.Run("ip", "rule", "add", "from", ex.SubnetCIDR, "lookup", tableID)
		}
	}
	return nil
}

// reconcileTrafficControl applies non-disruptive HTB + FQ-CoDel rate limiting on wg0.
func (n *NCReconciler) reconcileTrafficControl(exits []state.AgentNCExit, peers []state.AgentPeer) error {
	hasLimits := false
	for _, p := range peers {
		if p.BandwidthLimitMbps > 0 {
			hasLimits = true
			break
		}
	}
	for _, ex := range exits {
		if ex.GuaranteedMbps > 0 {
			hasLimits = true
			break
		}
	}
	if !hasLimits {
		return nil
	}

	// Ensure root HTB qdisc and default class exist without tearing down wg0.
	_, _ = n.runner.Run("tc", "qdisc", "replace", "dev", WGClientInterface, "root", "handle", "1:", "htb", "default", "999")
	_, _ = n.runner.Run("tc", "class", "replace", "dev", WGClientInterface, "parent", "1:", "classid", "1:1", "htb", "rate", "1000mbit", "ceil", "1000mbit")
	_, _ = n.runner.Run("tc", "class", "replace", "dev", WGClientInterface, "parent", "1:1", "classid", "1:999", "htb", "rate", "100mbit", "ceil", "1000mbit")

	// Per-exit guaranteed bandwidth class.
	for _, ex := range exits {
		if ex.GuaranteedMbps <= 0 {
			continue
		}
		classID := fmt.Sprintf("1:%d", 10+ex.ExitID)
		rate := fmt.Sprintf("%dmbit", ex.GuaranteedMbps)
		_, _ = n.runner.Run("tc", "class", "replace", "dev", WGClientInterface, "parent", "1:1", "classid", classID, "htb", "rate", rate, "ceil", "1000mbit")
		_, _ = n.runner.Run("tc", "qdisc", "replace", "dev", WGClientInterface, "parent", classID, "fq_codel")
		_, _ = n.runner.Run("tc", "filter", "replace", "dev", WGClientInterface, "protocol", "ip", "parent", "1:", "prio", "20",
			"u32", "match", "ip", "dst", ex.SubnetCIDR, "flowid", classID)
	}

	// Per-user /32 rate ceiling.
	for idx, p := range peers {
		if p.BandwidthLimitMbps <= 0 {
			continue
		}
		classID := fmt.Sprintf("1:%d", 100+idx)
		rate := fmt.Sprintf("%dmbit", p.BandwidthLimitMbps)
		_, _ = n.runner.Run("tc", "class", "replace", "dev", WGClientInterface, "parent", "1:1", "classid", classID, "htb", "rate", rate, "ceil", rate)
		_, _ = n.runner.Run("tc", "qdisc", "replace", "dev", WGClientInterface, "parent", classID, "fq_codel")
		_, _ = n.runner.Run("tc", "filter", "replace", "dev", WGClientInterface, "protocol", "ip", "parent", "1:", "prio", "10",
			"u32", "match", "ip", "dst", p.ClientAddress, "flowid", classID)
	}
	return nil
}

func subnetGatewayCIDR(subnetCIDR string) (string, error) {
	prefix, err := netip.ParsePrefix(strings.TrimSpace(subnetCIDR))
	if err != nil || !prefix.Addr().Is4() {
		return "", fmt.Errorf("invalid IPv4 subnet %q", subnetCIDR)
	}
	b := prefix.Masked().Addr().As4()
	return fmt.Sprintf("%d.%d.%d.1/%d", b[0], b[1], b[2], prefix.Bits()), nil
}
