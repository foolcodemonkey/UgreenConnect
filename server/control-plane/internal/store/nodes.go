package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

type Node struct {
	ID                    int64  `json:"id"`
	TeamID                int64  `json:"teamId"`
	Name                  string `json:"name"`
	Role                  string `json:"role"`
	Endpoint              string `json:"endpoint"`
	WGPublicKey           string `json:"wgPublicKey"`
	WGListenPort          int    `json:"wgListenPort"`
	ConfigVersion         int64  `json:"configVersion"`
	ReportedConfigVersion int64  `json:"reportedConfigVersion"`
	ExpectedExitIP        string `json:"expectedExitIp"`
	ReportedExitIP        string `json:"reportedExitIp"`
	IPDrifted             bool   `json:"ipDrifted"`
	Status                string `json:"status"`
	LastHeartbeatAt       int64  `json:"lastHeartbeatAt"`
	CreatedAt             int64  `json:"createdAt"`
}

type CreatedNode struct {
	Node        Node   `json:"node"`
	EnrollToken string `json:"enrollToken"`
}

type Exit struct {
	ID              int64  `json:"id"`
	TeamID          int64  `json:"teamId"`
	Name            string `json:"name"`
	ExitType        string `json:"exitType"`
	ISPUpstreamAddr string `json:"ispUpstreamAddr,omitempty"`
	NCNodeID        int64  `json:"ncNodeId"`
	ExitNodeID      int64  `json:"exitNodeId"`
	SubnetCIDR      string `json:"subnetCidr"`
	GuaranteedMbps  int    `json:"guaranteedMbps"`
	Status          string `json:"status"`
	ExpectedExitIP  string `json:"expectedExitIp,omitempty"`
	ReportedExitIP  string `json:"reportedExitIp,omitempty"`
	IPDrifted       bool   `json:"ipDrifted,omitempty"`
	NodeStatus      string `json:"nodeStatus,omitempty"`
	CreatedAt       int64  `json:"createdAt"`
}

func (s *Store) CreateNode(teamID int64, name, role, endpoint, expectedExitIP string, wgListenPort int) (CreatedNode, error) {
	name = strings.TrimSpace(name)
	role = strings.ToLower(strings.TrimSpace(role))
	if name == "" || (role != "nc" && role != "exit") {
		return CreatedNode{}, ErrInvalidInput
	}
	if wgListenPort <= 0 || wgListenPort > 65535 {
		wgListenPort = 51820
	}
	enrollToken, err := randomHex(24)
	if err != nil {
		return CreatedNode{}, err
	}
	now := nowUnix()
	res, err := s.db.Exec(`
		INSERT INTO nodes (team_id, name, role, endpoint, wg_listen_port, enroll_token_hash, expected_exit_ip, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?)
	`, teamID, name, role, strings.TrimSpace(endpoint), wgListenPort, hashToken(enrollToken), strings.TrimSpace(expectedExitIP), now, now)
	if err != nil {
		return CreatedNode{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return CreatedNode{}, err
	}
	return CreatedNode{
		Node: Node{
			ID:             id,
			TeamID:         teamID,
			Name:           name,
			Role:           role,
			Endpoint:       strings.TrimSpace(endpoint),
			WGListenPort:   wgListenPort,
			ConfigVersion:  1,
			ExpectedExitIP: strings.TrimSpace(expectedExitIP),
			Status:         "pending",
			CreatedAt:      now,
		},
		EnrollToken: enrollToken,
	}, nil
}

func (s *Store) ListNodes(teamID int64) ([]Node, error) {
	rows, err := s.db.Query(`
		SELECT id, team_id, name, role, endpoint, wg_public_key, wg_listen_port,
		       config_version, reported_config_version, expected_exit_ip, reported_exit_ip,
		       ip_drifted, status, last_heartbeat_at, created_at
		FROM nodes
		WHERE team_id = ?
		ORDER BY id ASC
	`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	nodes := make([]Node, 0)
	for rows.Next() {
		var n Node
		var drifted int
		if err := rows.Scan(
			&n.ID, &n.TeamID, &n.Name, &n.Role, &n.Endpoint, &n.WGPublicKey, &n.WGListenPort,
			&n.ConfigVersion, &n.ReportedConfigVersion, &n.ExpectedExitIP, &n.ReportedExitIP,
			&drifted, &n.Status, &n.LastHeartbeatAt, &n.CreatedAt,
		); err != nil {
			return nil, err
		}
		n.IPDrifted = drifted != 0
		nodes = append(nodes, n)
	}
	return nodes, rows.Err()
}

func (s *Store) CreateExit(teamID int64, name, exitType, ispUpstreamAddr string, ncNodeID, exitNodeID int64, subnetCIDR string, guaranteedMbps int) (Exit, error) {
	name = strings.TrimSpace(name)
	if name == "" || ncNodeID <= 0 || exitNodeID <= 0 {
		return Exit{}, ErrInvalidInput
	}
	exitType = strings.ToLower(strings.TrimSpace(exitType))
	if exitType != "isp_proxy" {
		exitType = "kernel_wg"
	}
	ispUpstreamAddr = strings.TrimSpace(ispUpstreamAddr)
	if guaranteedMbps < 0 {
		guaranteedMbps = 0
	}

	// Verify node roles belong to this team.
	var ncRole, exitRole string
	if err := s.db.QueryRow(`SELECT role FROM nodes WHERE id = ? AND team_id = ?`, ncNodeID, teamID).Scan(&ncRole); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Exit{}, ErrNotFound
		}
		return Exit{}, err
	}
	if err := s.db.QueryRow(`SELECT role FROM nodes WHERE id = ? AND team_id = ?`, exitNodeID, teamID).Scan(&exitRole); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Exit{}, ErrNotFound
		}
		return Exit{}, err
	}
	if ncRole != "nc" || exitRole != "exit" {
		return Exit{}, ErrInvalidInput
	}

	now := nowUnix()
	tx, err := s.db.Begin()
	if err != nil {
		return Exit{}, err
	}
	defer tx.Rollback()

	placeholderCIDR := strings.TrimSpace(subnetCIDR)
	if placeholderCIDR == "" {
		placeholderCIDR = "pending"
	}
	res, err := tx.Exec(`
		INSERT INTO exits (team_id, name, exit_type, isp_upstream_addr, nc_node_id, exit_node_id, subnet_cidr, guaranteed_mbps, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?)
	`, teamID, name, exitType, ispUpstreamAddr, ncNodeID, exitNodeID, placeholderCIDR, guaranteedMbps, now, now)
	if err != nil {
		return Exit{}, err
	}
	exitID, err := res.LastInsertId()
	if err != nil {
		return Exit{}, err
	}
	if placeholderCIDR == "pending" {
		octet := int(exitID)
		if octet > 254 {
			return Exit{}, fmt.Errorf("exit id %d exceeds default /24 pool; specify subnetCidr explicitly", exitID)
		}
		placeholderCIDR = fmt.Sprintf("10.100.%d.0/24", octet)
		if _, err := tx.Exec(`UPDATE exits SET subnet_cidr = ? WHERE id = ?`, placeholderCIDR, exitID); err != nil {
			return Exit{}, err
		}
	}

	if _, err := tx.Exec(`UPDATE nodes SET config_version = config_version + 1, updated_at = ? WHERE id IN (?, ?)`, now, ncNodeID, exitNodeID); err != nil {
		return Exit{}, err
	}
	if err := tx.Commit(); err != nil {
		return Exit{}, err
	}

	return Exit{
		ID:              exitID,
		TeamID:          teamID,
		Name:            name,
		ExitType:        exitType,
		ISPUpstreamAddr: ispUpstreamAddr,
		NCNodeID:        ncNodeID,
		ExitNodeID:      exitNodeID,
		SubnetCIDR:      placeholderCIDR,
		GuaranteedMbps:  guaranteedMbps,
		Status:          "active",
		CreatedAt:       now,
	}, nil
}

func (s *Store) ListAllExits(teamID int64) ([]Exit, error) {
	rows, err := s.db.Query(`
		SELECT e.id, e.team_id, e.name, e.exit_type, e.isp_upstream_addr, e.nc_node_id, e.exit_node_id, e.subnet_cidr, e.guaranteed_mbps, e.status,
		       n.expected_exit_ip, n.reported_exit_ip, n.ip_drifted, n.status, e.created_at
		FROM exits e
		JOIN nodes n ON n.id = e.exit_node_id
		WHERE e.team_id = ?
		ORDER BY e.id ASC
	`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	exits := make([]Exit, 0)
	for rows.Next() {
		var e Exit
		var drifted int
		if err := rows.Scan(
			&e.ID, &e.TeamID, &e.Name, &e.ExitType, &e.ISPUpstreamAddr, &e.NCNodeID, &e.ExitNodeID, &e.SubnetCIDR, &e.GuaranteedMbps, &e.Status,
			&e.ExpectedExitIP, &e.ReportedExitIP, &drifted, &e.NodeStatus, &e.CreatedAt,
		); err != nil {
			return nil, err
		}
		e.IPDrifted = drifted != 0
		exits = append(exits, e)
	}
	return exits, rows.Err()
}

func (s *Store) GrantUserExit(teamID, userID, exitID int64) error {
	var userCount, exitCount int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM users WHERE id = ? AND team_id = ?`, userID, teamID).Scan(&userCount); err != nil {
		return err
	}
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM exits WHERE id = ? AND team_id = ?`, exitID, teamID).Scan(&exitCount); err != nil {
		return err
	}
	if userCount == 0 || exitCount == 0 {
		return ErrNotFound
	}
	_, err := s.db.Exec(`INSERT OR IGNORE INTO user_exits (user_id, exit_id, created_at) VALUES (?, ?, ?)`, userID, exitID, nowUnix())
	return err
}
