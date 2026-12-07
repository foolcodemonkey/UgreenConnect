package netctl_test

import (
	"errors"
	"strings"
	"testing"

	"ugreen-connect/gateway-agent/internal/netctl"
	"ugreen-connect/gateway-agent/internal/state"
)

type fakeRunner struct {
	cmds    []string
	failSet map[string]bool
	outputs map[string]string
}

func newFakeRunner() *fakeRunner {
	return &fakeRunner{
		failSet: map[string]bool{},
		outputs: map[string]string{},
	}
}

func (f *fakeRunner) Run(name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	f.cmds = append(f.cmds, line)
	if out, ok := f.outputs[line]; ok {
		return out, nil
	}
	if f.failSet[line] {
		return "", errors.New("simulated not found")
	}
	return "", nil
}

func (f *fakeRunner) WriteKeyFile(path, content string) error {
	f.cmds = append(f.cmds, "write-key "+path)
	return nil
}

func (f *fakeRunner) hasCmd(substr string) bool {
	for _, c := range f.cmds {
		if strings.Contains(c, substr) {
			return true
		}
	}
	return false
}

func TestNCReconcilerZeroDisruptionPeerDiffAndTC(t *testing.T) {
	fr := newFakeRunner()
	fr.failSet["ip link show wg0"] = true
	fr.failSet["ip link show wg-exit-1"] = true
	fr.failSet["iptables -t mangle -C FORWARD -p tcp --tcp-flags SYN,RST SYN -j TCPMSS --clamp-mss-to-pmtu"] = true

	rec := netctl.NewNCReconciler(fr, "/etc/ugreen-agent/wg.key")

	cfg1 := state.AgentConfig{
		NodeID:        1,
		Role:          "nc",
		ConfigVersion: 1,
		WGListenPort:  51820,
		Peers: []state.AgentPeer{
			{UserID: 1, ExitID: 1, ClientPublicKey: "PUB_A", ClientAddress: "10.100.1.2/32", BandwidthLimitMbps: 5},
			{UserID: 2, ExitID: 1, ClientPublicKey: "PUB_B", ClientAddress: "10.100.1.3/32", BandwidthLimitMbps: 0},
		},
		Exits: []state.AgentNCExit{
			{
				ExitID: 1, Name: "美国1号店", SubnetCIDR: "10.100.1.0/24", GuaranteedMbps: 10,
				ExitEndpoint: "43.166.168.114:51820", ExitPublicKey: "EXIT_PUB_1",
				TunnelLocalIP: "10.200.2.1/30", TunnelPeerIP: "10.200.2.2/30",
			},
		},
	}

	if err := rec.Reconcile("PRIV_NC", cfg1); err != nil {
		t.Fatalf("reconcile 1 failed: %v", err)
	}
	if !fr.hasCmd("wg set wg0 peer PUB_A allowed-ips 10.100.1.2/32") {
		t.Fatalf("expected PUB_A added, cmds=%v", fr.cmds)
	}
	if !fr.hasCmd("ip rule add from 10.100.1.0/24 lookup 101") {
		t.Fatalf("expected policy rule for exit 1, cmds=%v", fr.cmds)
	}
	if !fr.hasCmd("tc class replace dev wg0 parent 1:1 classid 1:100 htb rate 5mbit ceil 5mbit") {
		t.Fatalf("expected tc per-user limit for PUB_A, cmds=%v", fr.cmds)
	}
	if !fr.hasCmd("tc class replace dev wg0 parent 1:1 classid 1:11 htb rate 10mbit ceil 1000mbit") {
		t.Fatalf("expected tc per-exit guaranteed class, cmds=%v", fr.cmds)
	}

	// Second reconcile: kick PUB_B, add PUB_C, keep PUB_A untouched!
	fr.cmds = nil
	delete(fr.failSet, "ip link show wg0")
	delete(fr.failSet, "ip link show wg-exit-1")
	fr.outputs["ip rule show"] = "32765: from 10.100.1.0/24 lookup 101"

	cfg2 := cfg1
	cfg2.ConfigVersion = 2
	cfg2.Peers = []state.AgentPeer{
		{UserID: 1, ExitID: 1, ClientPublicKey: "PUB_A", ClientAddress: "10.100.1.2/32", BandwidthLimitMbps: 5},
		{UserID: 3, ExitID: 1, ClientPublicKey: "PUB_C", ClientAddress: "10.100.1.4/32", BandwidthLimitMbps: 8},
	}

	if err := rec.Reconcile("PRIV_NC", cfg2); err != nil {
		t.Fatalf("reconcile 2 failed: %v", err)
	}
	if fr.hasCmd("ip link del") || fr.hasCmd("ip link add wg0") {
		t.Fatalf("wg0 must NOT be recreated during hot update, cmds=%v", fr.cmds)
	}
	if fr.hasCmd("peer PUB_A") {
		t.Fatalf("active peer PUB_A must NOT be touched when unchanged, cmds=%v", fr.cmds)
	}
	if !fr.hasCmd("wg set wg0 peer PUB_B remove") {
		t.Fatalf("kicked peer PUB_B must be removed, cmds=%v", fr.cmds)
	}
	if !fr.hasCmd("wg set wg0 peer PUB_C allowed-ips 10.100.1.4/32") {
		t.Fatalf("new peer PUB_C must be added, cmds=%v", fr.cmds)
	}
}

func TestExitReconcilerFirewallAndNAT(t *testing.T) {
	fr := newFakeRunner()
	fr.failSet["ip link show wg0"] = true
	fr.failSet["iptables -C INPUT -p udp --dport 51820 -j UGREEN_EXIT_IN"] = true
	fr.failSet["iptables -C FORWARD -i wg0 -j UGREEN_EXIT_FWD"] = true
	fr.failSet["iptables -t nat -C POSTROUTING -s 10.100.1.0/24 -o eth0 -j MASQUERADE"] = true

	rec := netctl.NewExitReconciler(fr, "/etc/ugreen-agent/wg.key", "eth0")
	cfg := state.AgentConfig{
		NodeID:        2,
		Role:          "exit",
		ConfigVersion: 1,
		WGListenPort:  51820,
		NCPeers: []state.AgentExitNCPeer{
			{
				NCNodeID: 1, NCEndpoint: "120.79.1.10:51820", NCPublicKey: "NC_PUB_1",
				AllowedSubnets: []string{"10.100.1.0/24"},
				TunnelLocalIP:  "10.200.2.2/30", TunnelPeerIP: "10.200.2.1/30",
			},
		},
	}

	if err := rec.Reconcile("PRIV_EXIT", cfg); err != nil {
		t.Fatalf("exit reconcile failed: %v", err)
	}
	if !fr.hasCmd("iptables -A UGREEN_EXIT_IN -s 120.79.1.10/32 -j ACCEPT") {
		t.Fatalf("expected NC source IP whitelist, cmds=%v", fr.cmds)
	}
	if !fr.hasCmd("iptables -A UGREEN_EXIT_IN -j DROP") {
		t.Fatalf("expected default DROP on WG UDP port, cmds=%v", fr.cmds)
	}
	if !fr.hasCmd("iptables -A UGREEN_EXIT_FWD -d 169.254.169.254/32 -j DROP") {
		t.Fatalf("expected metadata SSRF block, cmds=%v", fr.cmds)
	}
	if !fr.hasCmd("iptables -A UGREEN_EXIT_FWD -p tcp --dport 25 -j DROP") {
		t.Fatalf("expected TCP 25 spam block, cmds=%v", fr.cmds)
	}
	if !fr.hasCmd("iptables -t nat -A POSTROUTING -s 10.100.1.0/24 -o eth0 -j MASQUERADE") {
		t.Fatalf("expected NAT MASQUERADE, cmds=%v", fr.cmds)
	}
}
