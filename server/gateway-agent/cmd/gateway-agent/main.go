package main

import (
	"flag"
	"log"
	"path/filepath"
	"strings"
	"time"

	"ugreen-connect/gateway-agent/internal/client"
	"ugreen-connect/gateway-agent/internal/netctl"
	"ugreen-connect/gateway-agent/internal/state"
)

func main() {
	role := flag.String("role", "", "gateway role: nc or exit")
	controlURL := flag.String("control-url", "", "control-plane HTTPS base URL, e.g. https://cp.example.com")
	enrollToken := flag.String("enroll-token", "", "one-time enrollment token from control-plane")
	endpoint := flag.String("endpoint", "", "optional public endpoint ip:port for this node")
	outIface := flag.String("out-iface", "", "optional outbound internet interface for exit NAT (e.g. eth0)")
	stateFile := flag.String("state-file", "/etc/ugreen-agent/state.json", "path to local persistent state file")
	interval := flag.Duration("interval", 12*time.Second, "heartbeat polling interval")
	dryRun := flag.Bool("dry-run", false, "log wg/ip/iptables/tc commands without executing")
	flag.Parse()

	st, err := state.Load(*stateFile)
	if err != nil {
		log.Fatalf("load state: %v", err)
	}
	if *role != "" {
		st.Role = strings.ToLower(strings.TrimSpace(*role))
	}
	if *controlURL != "" {
		st.ControlURL = strings.TrimRight(strings.TrimSpace(*controlURL), "/")
	}
	if st.Role != "nc" && st.Role != "exit" {
		log.Fatalf("invalid -role %q: must be 'nc' or 'exit'", st.Role)
	}
	if st.ControlURL == "" {
		log.Fatalf("-control-url is required")
	}
	if err := st.EnsureWGKeyPair(); err != nil {
		log.Fatalf("generate wg keypair: %v", err)
	}

	api := client.New(st.ControlURL)

	// Enroll on first start using one-time enroll token.
	if st.NodeToken == "" {
		if strings.TrimSpace(*enrollToken) == "" {
			log.Fatalf("node not enrolled: provide -enroll-token on first start")
		}
		var publicIP string
		if st.Role == "exit" {
			publicIP = client.DetectPublicIP()
		}
		res, err := api.Enroll(*enrollToken, st.WGPublicKey, *endpoint, publicIP)
		if err != nil {
			log.Fatalf("enroll failed: %v", err)
		}
		st.NodeID = res.Node.ID
		st.NodeToken = res.NodeToken
		if err := state.Save(*stateFile, st); err != nil {
			log.Fatalf("save state after enroll: %v", err)
		}
		log.Printf("enrolled node id=%d role=%s wgPub=%s", st.NodeID, st.Role, st.WGPublicKey)
	}

	runner := &netctl.ExecRunner{DryRun: *dryRun}
	// Place wg key under /etc/wireguard/ so Ubuntu 25/26 AppArmor wg profile permits reading it.
	keyPath := "/etc/wireguard/ugreen-agent.key"
	if *dryRun {
		keyPath = filepath.Join(filepath.Dir(*stateFile), "wg.key")
	}
	ncRec := netctl.NewNCReconciler(runner, keyPath)
	exitRec := netctl.NewExitReconciler(runner, keyPath, *outIface)

	applyConfig := func(cfg state.AgentConfig) error {
		if st.Role == "nc" {
			return ncRec.Reconcile(st.WGPrivateKey, cfg)
		}
		return exitRec.Reconcile(st.WGPrivateKey, cfg)
	}

	// Offline disaster recovery: apply cached config immediately on boot before contacting control-plane.
	var appliedVersion int64
	if st.LastConfig != nil {
		log.Printf("applying cached local config version=%d before first heartbeat", st.LastConfig.ConfigVersion)
		if err := applyConfig(*st.LastConfig); err != nil {
			log.Printf("warn: apply cached config failed: %v", err)
		} else {
			appliedVersion = st.LastConfig.ConfigVersion
		}
	}

	syncOnce := func() {
		var reportedIP string
		if st.Role == "exit" {
			reportedIP = client.DetectPublicIP()
		}
		hb, err := api.Heartbeat(st.NodeToken, appliedVersion, reportedIP)
		if err != nil {
			log.Printf("warn: control-plane heartbeat failed (keeping existing data plane): %v", err)
			return
		}
		if hb.IPDrifted {
			log.Printf("ALERT: exit public IP drifted! expected=%s reported=%s", hb.ExpectedExitIP, reportedIP)
		}
		if !hb.NeedSync && appliedVersion > 0 {
			return
		}
		cfg, err := api.GetConfig(st.NodeToken)
		if err != nil {
			log.Printf("warn: fetch agent config failed (keeping existing data plane): %v", err)
			return
		}
		if err := applyConfig(cfg); err != nil {
			log.Printf("error: apply config version=%d failed: %v", cfg.ConfigVersion, err)
			return
		}
		appliedVersion = cfg.ConfigVersion
		st.LastConfig = &cfg
		if err := state.Save(*stateFile, st); err != nil {
			log.Printf("warn: persist state cache failed: %v", err)
		}
		log.Printf("synced role=%s configVersion=%d", st.Role, appliedVersion)
	}

	log.Printf("gateway-agent started node=%d role=%s interval=%s dryRun=%v", st.NodeID, st.Role, *interval, *dryRun)
	syncOnce()
	ticker := time.NewTicker(*interval)
	defer ticker.Stop()
	for range ticker.C {
		syncOnce()
	}
}
