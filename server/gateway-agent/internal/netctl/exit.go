package netctl

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"ugreen-connect/gateway-agent/internal/state"
)

const (
	WGExitInterface = "wg0"
	ExitInputChain  = "UGREEN_EXIT_IN"
	ExitFwdChain    = "UGREEN_EXIT_FWD"
)

var blockedExitCIDRs = []string{
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"127.0.0.0/8",
	"169.254.169.254/32",
}

type ExitReconciler struct {
	runner   Runner
	keyPath  string
	outIface string
	baseInit bool
}

func NewExitReconciler(runner Runner, keyPath, outIface string) *ExitReconciler {
	return &ExitReconciler{
		runner:   runner,
		keyPath:  keyPath,
		outIface: strings.TrimSpace(outIface),
	}
}

func (e *ExitReconciler) Reconcile(wgPrivateKey string, cfg state.AgentConfig) error {
	if err := e.runner.WriteKeyFile(e.keyPath, wgPrivateKey); err != nil {
		return err
	}
	port := cfg.WGListenPort
	if port <= 0 {
		port = 51820
	}

	if !e.baseInit {
		_, _ = e.runner.Run("sysctl", "-w", "net.ipv4.ip_forward=1")
		if _, err := e.runner.Run("iptables", "-t", "mangle", "-C", "FORWARD", "-p", "tcp", "--tcp-flags", "SYN,RST", "SYN", "-j", "TCPMSS", "--clamp-mss-to-pmtu"); err != nil {
			_, _ = e.runner.Run("iptables", "-t", "mangle", "-A", "FORWARD", "-p", "tcp", "--tcp-flags", "SYN,RST", "SYN", "-j", "TCPMSS", "--clamp-mss-to-pmtu")
		}
		if _, err := e.runner.Run("ip", "link", "show", WGExitInterface); err != nil {
			if _, err := e.runner.Run("ip", "link", "add", WGExitInterface, "type", "wireguard"); err != nil {
				return err
			}
		}
		if _, err := e.runner.Run("wg", "set", WGExitInterface, "private-key", e.keyPath, "listen-port", strconv.Itoa(port)); err != nil {
			return err
		}
		if _, err := e.runner.Run("ip", "link", "set", "dev", WGExitInterface, "mtu", strconv.Itoa(WGDefaultMTU), "up"); err != nil {
			return err
		}
		e.baseInit = true
	}

	// Configure paired NC peers on wg0.
	ncIPs := make([]string, 0, len(cfg.NCPeers))
	allSubnets := make([]string, 0)
	for _, peer := range cfg.NCPeers {
		if strings.TrimSpace(peer.NCPublicKey) == "" {
			continue
		}
		allowed := make([]string, 0, len(peer.AllowedSubnets)+1)
		if peer.TunnelPeerIP != "" {
			allowed = append(allowed, stripPrefixTo32(peer.TunnelPeerIP))
		}
		allowed = append(allowed, peer.AllowedSubnets...)
		allSubnets = append(allSubnets, peer.AllowedSubnets...)

		args := []string{"set", WGExitInterface, "peer", peer.NCPublicKey, "allowed-ips", strings.Join(allowed, ",")}
		if peer.NCEndpoint != "" {
			args = append(args, "endpoint", peer.NCEndpoint, "persistent-keepalive", "25")
		}
		if _, err := e.runner.Run("wg", args...); err != nil {
			return err
		}
		if peer.TunnelLocalIP != "" {
			_, _ = e.runner.Run("ip", "addr", "replace", peer.TunnelLocalIP, "dev", WGExitInterface)
		}
		for _, sub := range peer.AllowedSubnets {
			_, _ = e.runner.Run("ip", "route", "replace", sub, "dev", WGExitInterface)
		}
		if ip := extractIPv4Host(peer.NCEndpoint); ip != "" {
			ncIPs = append(ncIPs, ip)
		}
	}

	return e.reconcileFirewallAndNAT(port, ncIPs, allSubnets)
}

func (e *ExitReconciler) reconcileFirewallAndNAT(wgPort int, ncSourceIPs, allowedSubnets []string) error {
	// 1. Source IP whitelist for WireGuard UDP port on INPUT.
	_, _ = e.runner.Run("iptables", "-N", ExitInputChain)
	_, _ = e.runner.Run("iptables", "-F", ExitInputChain)
	if _, err := e.runner.Run("iptables", "-C", "INPUT", "-p", "udp", "--dport", strconv.Itoa(wgPort), "-j", ExitInputChain); err != nil {
		_, _ = e.runner.Run("iptables", "-I", "INPUT", "1", "-p", "udp", "--dport", strconv.Itoa(wgPort), "-j", ExitInputChain)
	}
	for _, ip := range ncSourceIPs {
		_, _ = e.runner.Run("iptables", "-A", ExitInputChain, "-s", ip+"/32", "-j", "ACCEPT")
	}
	if len(ncSourceIPs) > 0 {
		_, _ = e.runner.Run("iptables", "-A", ExitInputChain, "-j", "DROP")
	}

	// 2. Anti-SSRF + Anti-Spam (TCP 25) on FORWARD from tunnel interface.
	_, _ = e.runner.Run("iptables", "-N", ExitFwdChain)
	_, _ = e.runner.Run("iptables", "-F", ExitFwdChain)
	if _, err := e.runner.Run("iptables", "-C", "FORWARD", "-i", WGExitInterface, "-j", ExitFwdChain); err != nil {
		_, _ = e.runner.Run("iptables", "-I", "FORWARD", "1", "-i", WGExitInterface, "-j", ExitFwdChain)
	}
	for _, cidr := range blockedExitCIDRs {
		_, _ = e.runner.Run("iptables", "-A", ExitFwdChain, "-d", cidr, "-j", "DROP")
	}
	_, _ = e.runner.Run("iptables", "-A", ExitFwdChain, "-p", "tcp", "--dport", "25", "-j", "DROP")
	_, _ = e.runner.Run("iptables", "-A", ExitFwdChain, "-j", "ACCEPT")

	// 3. NAT MASQUERADE for client subnets leaving to public internet.
	for _, sub := range allowedSubnets {
		args := []string{"-t", "nat", "-C", "POSTROUTING", "-s", sub}
		addArgs := []string{"-t", "nat", "-A", "POSTROUTING", "-s", sub}
		if e.outIface != "" {
			args = append(args, "-o", e.outIface)
			addArgs = append(addArgs, "-o", e.outIface)
		}
		args = append(args, "-j", "MASQUERADE")
		addArgs = append(addArgs, "-j", "MASQUERADE")
		if _, err := e.runner.Run("iptables", args...); err != nil {
			_, _ = e.runner.Run("iptables", addArgs...)
		}
	}
	return nil
}

func extractIPv4Host(endpoint string) string {
	host := strings.TrimSpace(endpoint)
	if idx := strings.LastIndex(host, ":"); idx > 0 {
		host = host[:idx]
	}
	host = strings.Trim(host, "[]")
	if addr, err := netip.ParseAddr(host); err == nil && addr.Is4() {
		return addr.String()
	}
	return ""
}

func stripPrefixTo32(cidr string) string {
	if prefix, err := netip.ParsePrefix(strings.TrimSpace(cidr)); err == nil && prefix.Addr().Is4() {
		return fmt.Sprintf("%s/32", prefix.Addr().String())
	}
	return cidr
}
