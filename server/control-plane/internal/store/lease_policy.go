package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

var (
	ErrPlatformNotAllowed = errors.New("platform not allowed by team plan")
	ErrQuotaExceeded      = errors.New("team quota exceeded")
	ErrKYCRequired        = errors.New("enterprise KYC not approved")
	ErrIPDrifted          = errors.New("exit IP drifted; connection blocked for shop safety")
	ErrNodeNotReady       = errors.New("gateway node not enrolled or missing WireGuard key")
)

type ConnectContract struct {
	ExitID         int64           `json:"exitId"`
	ExitName       string          `json:"exitName"`
	ExitType       string          `json:"exitType"`
	ExpectedExitIP string          `json:"expectedExitIp"`
	Primary        WireGuardConfig `json:"primary"`
	Routing        RoutingConfig   `json:"routing"`
	PolicyVersion  int64           `json:"policyVersion"`
}

type WireGuardConfig struct {
	Type             string `json:"type"`
	Endpoint         string `json:"endpoint"`
	ServerPublicKey  string `json:"serverPublicKey"`
	ClientPrivateKey string `json:"clientPrivateKey"`
	ClientPublicKey  string `json:"clientPublicKey"`
	ClientAddress    string `json:"clientAddress"`
	MTU              int    `json:"mtu"`
}

type RoutingConfig struct {
	Mode            string   `json:"mode"`
	BusinessPacks   []string `json:"businessPacks"`
	BypassCIDRs     []string `json:"bypassCidrs"`
	KillSwitch      bool     `json:"killSwitch"`
	BlockWebRTCStun bool     `json:"blockWebrtcStun"`
}

type PolicyResponse struct {
	Version       int64    `json:"version"`
	Changed       bool     `json:"changed"`
	DirectDomains []string `json:"directDomains,omitempty"`
	ProxyDomains  []string `json:"proxyDomains,omitempty"`
	BlockDomains  []string `json:"blockDomains,omitempty"`
}

func (s *Store) ListAuthorizedExits(teamID, userID int64, role string) ([]Exit, error) {
	if role == "admin" {
		return s.ListAllExits(teamID)
	}
	rows, err := s.db.Query(`
		SELECT e.id, e.team_id, e.name, e.exit_type, e.isp_upstream_addr, e.nc_node_id, e.exit_node_id, e.subnet_cidr, e.guaranteed_mbps, e.status,
		       n.expected_exit_ip, n.reported_exit_ip, n.ip_drifted, n.status, e.created_at
		FROM exits e
		JOIN user_exits ue ON ue.exit_id = e.id
		JOIN nodes n ON n.id = e.exit_node_id
		WHERE e.team_id = ? AND ue.user_id = ? AND e.status = 'active'
		ORDER BY e.id ASC
	`, teamID, userID)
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

func (s *Store) IssueConnectLease(teamID, userID int64, role, platform, clientIP string, exitID int64) (ConnectContract, error) {
	if exitID <= 0 {
		return ConnectContract{}, ErrInvalidInput
	}
	platform = normalizePlatform(platform)

	// 1. Check enterprise KYC gate + team plan quota + compliance routing settings.
	var (
		kycStatus        string
		allowedPlatforms string
		maxSeats         int
		maxExits         int
		routingMode      string
		businessPacksCSV string
		blockStunInt     int
	)
	if err := s.db.QueryRow(`
		SELECT kyc_status, allowed_platforms, max_seats, max_exits, routing_mode, business_packs, block_webrtc_stun
		FROM teams WHERE id = ?
	`, teamID).Scan(&kycStatus, &allowedPlatforms, &maxSeats, &maxExits, &routingMode, &businessPacksCSV, &blockStunInt); err != nil {
		return ConnectContract{}, err
	}
	if kycStatus != "approved" {
		return ConnectContract{}, ErrKYCRequired
	}
	if !platformAllowed(allowedPlatforms, platform) {
		return ConnectContract{}, ErrPlatformNotAllowed
	}

	// 2. Check user exit authorization (admins may access any active team exit).
	if role != "admin" {
		var granted int
		if err := s.db.QueryRow(`SELECT COUNT(1) FROM user_exits WHERE user_id = ? AND exit_id = ?`, userID, exitID).Scan(&granted); err != nil {
			return ConnectContract{}, err
		}
		if granted == 0 {
			return ConnectContract{}, ErrForbidden
		}
	}

	// 3. Load exit + NC node + Exit node details.
	var (
		exitName       string
		exitType       string
		ncNodeID       int64
		exitNodeID     int64
		subnetCIDR     string
		exitStatus     string
		ncEndpoint     string
		ncPubKey       string
		expectedExitIP string
		ipDrifted      int
	)
	err := s.db.QueryRow(`
		SELECT e.name, e.exit_type, e.nc_node_id, e.exit_node_id, e.subnet_cidr, e.status,
		       nc.endpoint, nc.wg_public_key,
		       ex.expected_exit_ip, ex.ip_drifted
		FROM exits e
		JOIN nodes nc ON nc.id = e.nc_node_id
		JOIN nodes ex ON ex.id = e.exit_node_id
		WHERE e.id = ? AND e.team_id = ?
	`, exitID, teamID).Scan(
		&exitName, &exitType, &ncNodeID, &exitNodeID, &subnetCIDR, &exitStatus,
		&ncEndpoint, &ncPubKey, &expectedExitIP, &ipDrifted,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return ConnectContract{}, ErrNotFound
	}
	if err != nil {
		return ConnectContract{}, err
	}
	if exitStatus != "active" {
		return ConnectContract{}, ErrForbidden
	}
	if ipDrifted != 0 {
		return ConnectContract{}, ErrIPDrifted
	}
	if strings.TrimSpace(ncEndpoint) == "" || strings.TrimSpace(ncPubKey) == "" {
		return ConnectContract{}, ErrNodeNotReady
	}

	now := nowUnix()
	tx, err := s.db.Begin()
	if err != nil {
		return ConnectContract{}, err
	}
	defer tx.Rollback()

	// 4. Reuse active lease for (userID, exitID) if present; otherwise allocate new /32 and WG keypair.
	var (
		clientPrivKey string
		clientPubKey  string
		clientAddr    string
		reused        bool
	)
	err = tx.QueryRow(`
		SELECT client_private_key, client_public_key, client_address
		FROM leases
		WHERE user_id = ? AND exit_id = ? AND status = 'active'
		ORDER BY id DESC LIMIT 1
	`, userID, exitID).Scan(&clientPrivKey, &clientPubKey, &clientAddr)
	if err == nil {
		reused = true
	} else if !errors.Is(err, sql.ErrNoRows) {
		return ConnectContract{}, err
	}

	if !reused {
		// Enforce active seats quota (distinct active leased users in team).
		var activeSeats int
		if err := tx.QueryRow(`
			SELECT COUNT(DISTINCT user_id) FROM leases
			WHERE team_id = ? AND status = 'active' AND user_id != ?
		`, teamID, userID).Scan(&activeSeats); err != nil {
			return ConnectContract{}, err
		}
		if maxSeats > 0 && activeSeats >= maxSeats {
			return ConnectContract{}, ErrQuotaExceeded
		}

		// Enforce active exits quota (distinct exits with active leases in team).
		var activeExits int
		if err := tx.QueryRow(`
			SELECT COUNT(DISTINCT exit_id) FROM leases
			WHERE team_id = ? AND status = 'active' AND exit_id != ?
		`, teamID, exitID).Scan(&activeExits); err != nil {
			return ConnectContract{}, err
		}
		if maxExits > 0 && activeExits >= maxExits {
			return ConnectContract{}, ErrQuotaExceeded
		}

		clientAddr, err = allocateClientAddressTx(tx, exitID, subnetCIDR)
		if err != nil {
			return ConnectContract{}, err
		}
		clientPrivKey, clientPubKey, err = GenerateWGKeyPair()
		if err != nil {
			return ConnectContract{}, err
		}
		if _, err := tx.Exec(`
			INSERT INTO leases (team_id, user_id, exit_id, nc_node_id, platform, client_public_key, client_private_key, client_address, status, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?)
		`, teamID, userID, exitID, ncNodeID, platform, clientPubKey, clientPrivKey, clientAddr, now, now); err != nil {
			return ConnectContract{}, err
		}
		if _, err := tx.Exec(`UPDATE nodes SET config_version = config_version + 1, updated_at = ? WHERE id = ?`, now, ncNodeID); err != nil {
			return ConnectContract{}, err
		}
	}

	var policyVersion int64 = 1
	_ = tx.QueryRow(`SELECT version FROM policies WHERE team_id = ?`, teamID).Scan(&policyVersion)

	if _, err := tx.Exec(
		`INSERT INTO audit_logs (team_id, user_id, exit_id, platform, client_ip, action, detail, created_at) VALUES (?, ?, ?, ?, ?, 'connect_lease', ?, ?)`,
		teamID, userID, exitID, platform, strings.TrimSpace(clientIP), fmt.Sprintf("addr=%s reused=%v", clientAddr, reused), now,
	); err != nil {
		return ConnectContract{}, err
	}

	if err := tx.Commit(); err != nil {
		return ConnectContract{}, err
	}

	if strings.TrimSpace(routingMode) == "" {
		routingMode = "whitelist_only"
	}
	bypassCIDRs := buildBypassCIDRs(ncEndpoint)
	return ConnectContract{
		ExitID:         exitID,
		ExitName:       exitName,
		ExitType:       exitType,
		ExpectedExitIP: expectedExitIP,
		Primary: WireGuardConfig{
			Type:             "wireguard",
			Endpoint:         ncEndpoint,
			ServerPublicKey:  ncPubKey,
			ClientPrivateKey: clientPrivKey,
			ClientPublicKey:  clientPubKey,
			ClientAddress:    clientAddr,
			MTU:              1280,
		},
		Routing: RoutingConfig{
			Mode:            routingMode,
			BusinessPacks:   cleanDomains(strings.Split(businessPacksCSV, ",")),
			BypassCIDRs:     bypassCIDRs,
			KillSwitch:      true,
			BlockWebRTCStun: blockStunInt != 0,
		},
		PolicyVersion: policyVersion,
	}, nil
}

func (s *Store) GetPolicy(teamID, clientVersion int64) (PolicyResponse, error) {
	var (
		version    int64
		directJSON string
		proxyJSON  string
		blockJSON  string
	)
	err := s.db.QueryRow(`
		SELECT version, direct_domains_json, proxy_domains_json, block_domains_json
		FROM policies
		WHERE team_id = ?
	`, teamID).Scan(&version, &directJSON, &proxyJSON, &blockJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return PolicyResponse{Version: 1, Changed: clientVersion != 1}, nil
	}
	if err != nil {
		return PolicyResponse{}, err
	}
	if clientVersion > 0 && clientVersion == version {
		return PolicyResponse{Version: version, Changed: false}, nil
	}
	var direct, proxy, block []string
	_ = json.Unmarshal([]byte(directJSON), &direct)
	_ = json.Unmarshal([]byte(proxyJSON), &proxy)
	_ = json.Unmarshal([]byte(blockJSON), &block)
	return PolicyResponse{
		Version:       version,
		Changed:       true,
		DirectDomains: nonNilSlice(direct),
		ProxyDomains:  nonNilSlice(proxy),
		BlockDomains:  nonNilSlice(block),
	}, nil
}

func (s *Store) UpdatePolicy(teamID int64, direct, proxy, block []string) (PolicyResponse, error) {
	directClean := cleanDomains(direct)
	proxyClean := cleanDomains(proxy)
	blockClean := cleanDomains(block)

	dBytes, _ := json.Marshal(directClean)
	pBytes, _ := json.Marshal(proxyClean)
	bBytes, _ := json.Marshal(blockClean)
	now := nowUnix()

	res, err := s.db.Exec(`
		UPDATE policies
		SET version = version + 1, direct_domains_json = ?, proxy_domains_json = ?, block_domains_json = ?, updated_at = ?
		WHERE team_id = ?
	`, string(dBytes), string(pBytes), string(bBytes), now, teamID)
	if err != nil {
		return PolicyResponse{}, err
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		if _, err := s.db.Exec(`
			INSERT INTO policies (team_id, version, direct_domains_json, proxy_domains_json, block_domains_json, updated_at)
			VALUES (?, 1, ?, ?, ?, ?)
		`, teamID, string(dBytes), string(pBytes), string(bBytes), now); err != nil {
			return PolicyResponse{}, err
		}
	}
	return s.GetPolicy(teamID, 0)
}

func allocateClientAddressTx(tx *sql.Tx, exitID int64, subnetCIDR string) (string, error) {
	prefix, err := netip.ParsePrefix(strings.TrimSpace(subnetCIDR))
	if err != nil || !prefix.Addr().Is4() {
		return "", fmt.Errorf("invalid IPv4 exit subnet %q", subnetCIDR)
	}
	used := map[string]bool{}
	rows, err := tx.Query(`SELECT client_address FROM leases WHERE exit_id = ? AND status = 'active'`, exitID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var addr string
		if err := rows.Scan(&addr); err != nil {
			return "", err
		}
		used[addr] = true
	}

	base := prefix.Masked().Addr().As4()
	// Reserve .0 (network), .1 (NC gateway), .255 (broadcast); allocate .2 .. .254.
	for host := 2; host <= 254; host++ {
		candidate := fmt.Sprintf("%d.%d.%d.%d/32", base[0], base[1], base[2], host)
		if !used[candidate] {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("exit %d subnet %s exhausted", exitID, subnetCIDR)
}

func platformAllowed(allowedCSV, platform string) bool {
	for _, item := range strings.Split(allowedCSV, ",") {
		if strings.TrimSpace(strings.ToLower(item)) == platform {
			return true
		}
	}
	return false
}

func buildBypassCIDRs(ncEndpoint string) []string {
	host := strings.TrimSpace(ncEndpoint)
	if idx := strings.LastIndex(host, ":"); idx > 0 {
		host = host[:idx]
	}
	host = strings.Trim(host, "[]")
	if ip, err := netip.ParseAddr(host); err == nil && ip.Is4() {
		return []string{ip.String() + "/32"}
	}
	return []string{}
}

func cleanDomains(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, d := range in {
		d = strings.ToLower(strings.TrimSpace(d))
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	return out
}

func nonNilSlice(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}
