package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

type EnrollResult struct {
	Node      Node   `json:"node"`
	NodeToken string `json:"nodeToken"`
}

type AgentHeartbeatResult struct {
	ConfigVersion  int64  `json:"configVersion"`
	NeedSync       bool   `json:"needSync"`
	IPDrifted      bool   `json:"ipDrifted"`
	ExpectedExitIP string `json:"expectedExitIp,omitempty"`
}

type AgentPeer struct {
	UserID             int64  `json:"userId"`
	ExitID             int64  `json:"exitId"`
	ClientPublicKey    string `json:"clientPublicKey"`
	ClientAddress      string `json:"clientAddress"`
	BandwidthLimitMbps int    `json:"bandwidthLimitMbps"`
}

type AgentNCExit struct {
	ExitID         int64  `json:"exitId"`
	Name           string `json:"name"`
	SubnetCIDR     string `json:"subnetCidr"`
	GuaranteedMbps int    `json:"guaranteedMbps"`
	ExitNodeID     int64  `json:"exitNodeId"`
	ExitEndpoint   string `json:"exitEndpoint"`
	ExitPublicKey  string `json:"exitPublicKey"`
	TunnelLocalIP  string `json:"tunnelLocalIp"`
	TunnelPeerIP   string `json:"tunnelPeerIp"`
}

type AgentExitNCPeer struct {
	NCNodeID       int64    `json:"ncNodeId"`
	NCEndpoint     string   `json:"ncEndpoint"`
	NCPublicKey    string   `json:"ncPublicKey"`
	AllowedSubnets []string `json:"allowedSubnets"`
	TunnelLocalIP  string   `json:"tunnelLocalIp"`
	TunnelPeerIP   string   `json:"tunnelPeerIp"`
}

type AgentConfig struct {
	NodeID         int64             `json:"nodeId"`
	Role           string            `json:"role"`
	ConfigVersion  int64             `json:"configVersion"`
	WGListenPort   int               `json:"wgListenPort"`
	ExpectedExitIP string            `json:"expectedExitIp,omitempty"`
	Peers          []AgentPeer       `json:"peers"`
	Exits          []AgentNCExit     `json:"exits"`
	NCPeers        []AgentExitNCPeer `json:"ncPeers"`
}

func (s *Store) EnrollAgent(enrollToken, wgPublicKey, endpoint, reportedExitIP string) (EnrollResult, error) {
	enrollToken = strings.TrimSpace(enrollToken)
	wgPublicKey = strings.TrimSpace(wgPublicKey)
	if enrollToken == "" || wgPublicKey == "" {
		return EnrollResult{}, ErrInvalidInput
	}

	var n Node
	var drifted int
	err := s.db.QueryRow(`
		SELECT id, team_id, name, role, endpoint, wg_public_key, wg_listen_port,
		       config_version, reported_config_version, expected_exit_ip, reported_exit_ip,
		       ip_drifted, status, last_heartbeat_at, created_at
		FROM nodes
		WHERE enroll_token_hash = ? AND enroll_token_hash != ''
	`, hashToken(enrollToken)).Scan(
		&n.ID, &n.TeamID, &n.Name, &n.Role, &n.Endpoint, &n.WGPublicKey, &n.WGListenPort,
		&n.ConfigVersion, &n.ReportedConfigVersion, &n.ExpectedExitIP, &n.ReportedExitIP,
		&drifted, &n.Status, &n.LastHeartbeatAt, &n.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return EnrollResult{}, ErrUnauthorized
	}
	if err != nil {
		return EnrollResult{}, err
	}

	nodeToken, err := randomHex(32)
	if err != nil {
		return EnrollResult{}, err
	}
	if strings.TrimSpace(endpoint) != "" {
		n.Endpoint = strings.TrimSpace(endpoint)
	}
	if strings.TrimSpace(reportedExitIP) != "" {
		n.ReportedExitIP = strings.TrimSpace(reportedExitIP)
		if n.Role == "exit" && n.ExpectedExitIP == "" {
			n.ExpectedExitIP = n.ReportedExitIP
		}
	}
	now := nowUnix()

	tx, err := s.db.Begin()
	if err != nil {
		return EnrollResult{}, err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`
		UPDATE nodes
		SET wg_public_key = ?, endpoint = ?, expected_exit_ip = ?, reported_exit_ip = ?,
		    enroll_token_hash = '', node_token_hash = ?, status = 'online', last_heartbeat_at = ?,
		    config_version = config_version + 1, updated_at = ?
		WHERE id = ?
	`, wgPublicKey, n.Endpoint, n.ExpectedExitIP, n.ReportedExitIP, hashToken(nodeToken), now, now, n.ID); err != nil {
		return EnrollResult{}, err
	}

	// Bump paired nodes so they pick up the newly enrolled WG public key.
	if n.Role == "exit" {
		_, _ = tx.Exec(`UPDATE nodes SET config_version = config_version + 1, updated_at = ? WHERE id IN (SELECT nc_node_id FROM exits WHERE exit_node_id = ?)`, now, n.ID)
	} else if n.Role == "nc" {
		_, _ = tx.Exec(`UPDATE nodes SET config_version = config_version + 1, updated_at = ? WHERE id IN (SELECT exit_node_id FROM exits WHERE nc_node_id = ?)`, now, n.ID)
	}

	if _, err := tx.Exec(
		`INSERT INTO audit_logs (team_id, user_id, exit_id, platform, action, detail, created_at) VALUES (?, 0, 0, ?, 'agent_enroll', ?, ?)`,
		n.TeamID, n.Role, fmt.Sprintf("node=%d name=%s", n.ID, n.Name), now,
	); err != nil {
		return EnrollResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return EnrollResult{}, err
	}

	n.WGPublicKey = wgPublicKey
	n.Status = "online"
	n.LastHeartbeatAt = now
	n.ConfigVersion++
	n.IPDrifted = drifted != 0
	return EnrollResult{Node: n, NodeToken: nodeToken}, nil
}

func (s *Store) AgentHeartbeat(nodeToken string, reportedConfigVersion int64, reportedExitIP string) (AgentHeartbeatResult, error) {
	node, err := s.nodeByToken(nodeToken)
	if err != nil {
		return AgentHeartbeatResult{}, err
	}
	now := nowUnix()
	reportedExitIP = strings.TrimSpace(reportedExitIP)
	ipDrifted := node.IPDrifted

	if node.Role == "exit" && reportedExitIP != "" {
		if node.ExpectedExitIP != "" && reportedExitIP != node.ExpectedExitIP {
			if !ipDrifted {
				_ = s.RecordAudit(node.TeamID, 0, 0, "exit", "ip_drift_alert",
					fmt.Sprintf("node=%d expected=%s reported=%s", node.ID, node.ExpectedExitIP, reportedExitIP))
			}
			ipDrifted = true
		} else {
			ipDrifted = false
		}
	}

	driftedInt := 0
	if ipDrifted {
		driftedInt = 1
	}
	if _, err := s.db.Exec(`
		UPDATE nodes
		SET reported_config_version = ?, reported_exit_ip = CASE WHEN ? != '' THEN ? ELSE reported_exit_ip END,
		    ip_drifted = ?, status = 'online', last_heartbeat_at = ?, updated_at = ?
		WHERE id = ?
	`, reportedConfigVersion, reportedExitIP, reportedExitIP, driftedInt, now, now, node.ID); err != nil {
		return AgentHeartbeatResult{}, err
	}

	return AgentHeartbeatResult{
		ConfigVersion:  node.ConfigVersion,
		NeedSync:       reportedConfigVersion < node.ConfigVersion,
		IPDrifted:      ipDrifted,
		ExpectedExitIP: node.ExpectedExitIP,
	}, nil
}

func (s *Store) GetAgentConfig(nodeToken string) (AgentConfig, error) {
	node, err := s.nodeByToken(nodeToken)
	if err != nil {
		return AgentConfig{}, err
	}
	cfg := AgentConfig{
		NodeID:         node.ID,
		Role:           node.Role,
		ConfigVersion:  node.ConfigVersion,
		WGListenPort:   node.WGListenPort,
		ExpectedExitIP: node.ExpectedExitIP,
	}

	if node.Role == "nc" {
		// 1. Active client peers attached to this NC.
		pRows, err := s.db.Query(`
			SELECT l.user_id, l.exit_id, l.client_public_key, l.client_address, u.bandwidth_limit_mbps
			FROM leases l
			JOIN users u ON u.id = l.user_id
			WHERE l.nc_node_id = ? AND l.status = 'active' AND u.status = 'active'
			ORDER BY l.id ASC
		`, node.ID)
		if err != nil {
			return AgentConfig{}, err
		}
		defer pRows.Close()
		cfg.Peers = make([]AgentPeer, 0)
		for pRows.Next() {
			var p AgentPeer
			if err := pRows.Scan(&p.UserID, &p.ExitID, &p.ClientPublicKey, &p.ClientAddress, &p.BandwidthLimitMbps); err != nil {
				return AgentConfig{}, err
			}
			cfg.Peers = append(cfg.Peers, p)
		}

		// 2. Paired overseas exits for 1-to-N policy routing.
		eRows, err := s.db.Query(`
			SELECT e.id, e.name, e.subnet_cidr, e.guaranteed_mbps, e.exit_node_id, ex.endpoint, ex.wg_public_key
			FROM exits e
			JOIN nodes ex ON ex.id = e.exit_node_id
			WHERE e.nc_node_id = ? AND e.status = 'active'
			ORDER BY e.id ASC
		`, node.ID)
		if err != nil {
			return AgentConfig{}, err
		}
		defer eRows.Close()
		cfg.Exits = make([]AgentNCExit, 0)
		for eRows.Next() {
			var ex AgentNCExit
			if err := eRows.Scan(&ex.ExitID, &ex.Name, &ex.SubnetCIDR, &ex.GuaranteedMbps, &ex.ExitNodeID, &ex.ExitEndpoint, &ex.ExitPublicKey); err != nil {
				return AgentConfig{}, err
			}
			// Deterministic /30 point-to-point transit IPs between NC and Exit.
			ex.TunnelLocalIP = fmt.Sprintf("10.200.%d.1/30", ex.ExitID%250+1)
			ex.TunnelPeerIP = fmt.Sprintf("10.200.%d.2/30", ex.ExitID%250+1)
			cfg.Exits = append(cfg.Exits, ex)
		}
		return cfg, nil
	}

	// Role == "exit": list paired NC peers and allowed client subnets.
	rows, err := s.db.Query(`
		SELECT e.id, e.nc_node_id, nc.endpoint, nc.wg_public_key, e.subnet_cidr
		FROM exits e
		JOIN nodes nc ON nc.id = e.nc_node_id
		WHERE e.exit_node_id = ? AND e.status = 'active'
		ORDER BY e.id ASC
	`, node.ID)
	if err != nil {
		return AgentConfig{}, err
	}
	defer rows.Close()
	cfg.NCPeers = make([]AgentExitNCPeer, 0)
	for rows.Next() {
		var (
			exitID   int64
			ncID     int64
			ncEnd    string
			ncPub    string
			subnet   string
		)
		if err := rows.Scan(&exitID, &ncID, &ncEnd, &ncPub, &subnet); err != nil {
			return AgentConfig{}, err
		}
		cfg.NCPeers = append(cfg.NCPeers, AgentExitNCPeer{
			NCNodeID:       ncID,
			NCEndpoint:     ncEnd,
			NCPublicKey:    ncPub,
			AllowedSubnets: []string{subnet},
			TunnelLocalIP:  fmt.Sprintf("10.200.%d.2/30", exitID%250+1),
			TunnelPeerIP:   fmt.Sprintf("10.200.%d.1/30", exitID%250+1),
		})
	}
	return cfg, nil
}

func (s *Store) nodeByToken(nodeToken string) (Node, error) {
	nodeToken = strings.TrimSpace(nodeToken)
	if nodeToken == "" {
		return Node{}, ErrUnauthorized
	}
	var n Node
	var drifted int
	err := s.db.QueryRow(`
		SELECT id, team_id, name, role, endpoint, wg_public_key, wg_listen_port,
		       config_version, reported_config_version, expected_exit_ip, reported_exit_ip,
		       ip_drifted, status, last_heartbeat_at, created_at
		FROM nodes
		WHERE node_token_hash = ? AND node_token_hash != ''
	`, hashToken(nodeToken)).Scan(
		&n.ID, &n.TeamID, &n.Name, &n.Role, &n.Endpoint, &n.WGPublicKey, &n.WGListenPort,
		&n.ConfigVersion, &n.ReportedConfigVersion, &n.ExpectedExitIP, &n.ReportedExitIP,
		&drifted, &n.Status, &n.LastHeartbeatAt, &n.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Node{}, ErrUnauthorized
	}
	if err != nil {
		return Node{}, err
	}
	n.IPDrifted = drifted != 0
	return n, nil
}
