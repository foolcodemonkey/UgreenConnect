package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

type Team struct {
	ID                int64  `json:"id"`
	Name              string `json:"name"`
	CompanyName       string `json:"companyName"`
	CreditCode        string `json:"creditCode"`
	KYCStatus         string `json:"kycStatus"`
	AgreementSignedAt int64  `json:"agreementSignedAt"`
	Plan              string `json:"plan"`
	AllowedPlatforms  string `json:"allowedPlatforms"`
	MaxSeats          int    `json:"maxSeats"`
	MaxExits          int    `json:"maxExits"`
	RoutingMode       string `json:"routingMode"`
	BusinessPacks     string `json:"businessPacks"`
	BlockWebRTCStun   bool   `json:"blockWebrtcStun"`
	CreatedAt         int64  `json:"createdAt"`
}

type User struct {
	ID                 int64  `json:"id"`
	TeamID             int64  `json:"teamId"`
	Username           string `json:"username"`
	DisplayName        string `json:"displayName"`
	Role               string `json:"role"`
	Status             string `json:"status"`
	Department         string `json:"department"`
	BandwidthLimitMbps int    `json:"bandwidthLimitMbps"`
	CreatedAt          int64  `json:"createdAt"`
}

type IssuedTokens struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	ExpireIn     int    `json:"expireIn"`
}

type AuditLog struct {
	ID        int64  `json:"id"`
	TeamID    int64  `json:"teamId"`
	UserID    int64  `json:"userId"`
	ExitID    int64  `json:"exitId"`
	Platform  string `json:"platform"`
	ClientIP  string `json:"clientIp"`
	Action    string `json:"action"`
	Detail    string `json:"detail"`
	CreatedAt int64  `json:"createdAt"`
}

func (s *Store) BootstrapDefaultTeamAndAdmin(teamName, plan, adminUser, adminPassword string) (bool, error) {
	var userCount int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM users`).Scan(&userCount); err != nil {
		return false, err
	}
	if userCount > 0 {
		return false, nil
	}
	adminUser = strings.TrimSpace(adminUser)
	if adminUser == "" {
		adminUser = "admin"
	}
	if strings.TrimSpace(adminPassword) == "" {
		return false, errors.New("empty database: set CONTROL_PLANE_ADMIN_PASSWORD before the first start")
	}
	teamName = strings.TrimSpace(teamName)
	if teamName == "" {
		teamName = "Default Team"
	}
	plan = normalizePlan(plan)
	allowedPlatforms, maxSeats, maxExits := planDefaults(plan)

	hash, err := bcrypt.GenerateFromPassword([]byte(adminPassword), bcrypt.DefaultCost)
	if err != nil {
		return false, err
	}
	now := nowUnix()
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	res, err := tx.Exec(
		`INSERT INTO teams (name, company_name, kyc_status, agreement_signed_at, plan, allowed_platforms, max_seats, max_exits, routing_mode, business_packs, block_webrtc_stun, created_at, updated_at) VALUES (?, ?, 'approved', ?, ?, ?, ?, ?, 'whitelist_only', 'ecommerce,ai', 1, ?, ?)`,
		teamName, teamName, now, plan, allowedPlatforms, maxSeats, maxExits, now, now,
	)
	if err != nil {
		return false, err
	}
	teamID, err := res.LastInsertId()
	if err != nil {
		return false, err
	}

	if _, err := tx.Exec(
		`INSERT INTO policies (team_id, version, direct_domains_json, proxy_domains_json, block_domains_json, updated_at) VALUES (?, 1, '[]', '[]', '[]', ?)`,
		teamID, now,
	); err != nil {
		return false, err
	}

	userRes, err := tx.Exec(
		`INSERT INTO users (team_id, username, display_name, role, status, department, bandwidth_limit_mbps, created_at, updated_at) VALUES (?, ?, ?, 'admin', 'active', 'admin', 0, ?, ?)`,
		teamID, adminUser, adminUser, now, now,
	)
	if err != nil {
		return false, err
	}
	userID, err := userRes.LastInsertId()
	if err != nil {
		return false, err
	}

	if _, err := tx.Exec(
		`INSERT INTO user_identities (user_id, provider, provider_uid, secret_hash, created_at, updated_at) VALUES (?, 'password', ?, ?, ?, ?)`,
		userID, adminUser, string(hash), now, now,
	); err != nil {
		return false, err
	}

	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) Login(username, password, platform string) (IssuedTokens, User, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return IssuedTokens{}, User{}, ErrBadLogin
	}
	platform = normalizePlatform(platform)

	var (
		user       User
		secretHash string
	)
	err := s.db.QueryRow(`
		SELECT u.id, u.team_id, u.username, u.display_name, u.role, u.status, u.department, u.bandwidth_limit_mbps, u.created_at, i.secret_hash
		FROM user_identities i
		JOIN users u ON u.id = i.user_id
		WHERE i.provider = 'password' AND i.provider_uid = ?
	`, username).Scan(
		&user.ID, &user.TeamID, &user.Username, &user.DisplayName, &user.Role, &user.Status,
		&user.Department, &user.BandwidthLimitMbps, &user.CreatedAt, &secretHash,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return IssuedTokens{}, User{}, ErrBadLogin
	}
	if err != nil {
		return IssuedTokens{}, User{}, err
	}
	if user.Status != "active" {
		return IssuedTokens{}, User{}, ErrUnauthorized
	}
	if bcrypt.CompareHashAndPassword([]byte(secretHash), []byte(password)) != nil {
		return IssuedTokens{}, User{}, ErrBadLogin
	}

	tokens, err := s.issueTokens(user.ID, platform)
	if err != nil {
		return IssuedTokens{}, User{}, err
	}
	_ = s.RecordAudit(user.TeamID, user.ID, 0, platform, "login", "password")
	return tokens, user, nil
}

func (s *Store) Refresh(refreshToken, platform string) (IssuedTokens, error) {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return IssuedTokens{}, ErrUnauthorized
	}
	now := nowUnix()
	var (
		userID      int64
		savedPlat   string
		userStatus  string
		sessionID   int64
	)
	err := s.db.QueryRow(`
		SELECT s.id, s.user_id, s.platform, u.status
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.kind = 'refresh' AND s.expires_at > ?
	`, hashToken(refreshToken), now).Scan(&sessionID, &userID, &savedPlat, &userStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return IssuedTokens{}, ErrUnauthorized
	}
	if err != nil {
		return IssuedTokens{}, err
	}
	if userStatus != "active" {
		return IssuedTokens{}, ErrUnauthorized
	}
	if strings.TrimSpace(platform) == "" {
		platform = savedPlat
	}
	platform = normalizePlatform(platform)

	if _, err := s.db.Exec(`DELETE FROM sessions WHERE id = ? OR expires_at <= ?`, sessionID, now); err != nil {
		return IssuedTokens{}, err
	}
	return s.issueTokens(userID, platform)
}

func (s *Store) UserByAccessToken(accessToken string) (User, string, bool) {
	accessToken = strings.TrimSpace(accessToken)
	if accessToken == "" {
		return User{}, "", false
	}
	var (
		user     User
		platform string
	)
	err := s.db.QueryRow(`
		SELECT u.id, u.team_id, u.username, u.display_name, u.role, u.status, u.department, u.bandwidth_limit_mbps, u.created_at, s.platform
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.kind = 'access' AND s.expires_at > ?
	`, hashToken(accessToken), nowUnix()).Scan(
		&user.ID, &user.TeamID, &user.Username, &user.DisplayName, &user.Role, &user.Status,
		&user.Department, &user.BandwidthLimitMbps, &user.CreatedAt, &platform,
	)
	if err != nil || user.Status != "active" {
		return User{}, "", false
	}
	return user, platform, true
}

func (s *Store) Logout(accessToken string) error {
	user, platform, ok := s.UserByAccessToken(accessToken)
	if !ok {
		return nil
	}
	if _, err := s.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, user.ID); err != nil {
		return err
	}
	_ = s.RecordAudit(user.TeamID, user.ID, 0, platform, "logout", "")
	return nil
}

func (s *Store) ChangePassword(userID int64, oldPassword, newPassword string) error {
	var secretHash string
	var teamID int64
	err := s.db.QueryRow(`
		SELECT i.secret_hash, u.team_id
		FROM user_identities i
		JOIN users u ON u.id = i.user_id
		WHERE i.user_id = ? AND i.provider = 'password'
	`, userID).Scan(&secretHash, &teamID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrUnauthorized
	}
	if err != nil {
		return err
	}
	if bcrypt.CompareHashAndPassword([]byte(secretHash), []byte(oldPassword)) != nil {
		return ErrBadLogin
	}
	newHash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	now := nowUnix()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`UPDATE user_identities SET secret_hash = ?, updated_at = ? WHERE user_id = ? AND provider = 'password'`, string(newHash), now, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_ = s.RecordAudit(teamID, userID, 0, "", "change_password", "")
	return nil
}

func (s *Store) CreateUser(teamID int64, username, password, displayName, role, department string, bandwidthLimitMbps int) (User, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" {
		return User{}, ErrInvalidInput
	}
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = username
	}
	role = strings.TrimSpace(strings.ToLower(role))
	if role != "admin" {
		role = "member"
	}
	if bandwidthLimitMbps < 0 {
		bandwidthLimitMbps = 0
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return User{}, err
	}
	now := nowUnix()
	tx, err := s.db.Begin()
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()

	res, err := tx.Exec(
		`INSERT INTO users (team_id, username, display_name, role, status, department, bandwidth_limit_mbps, created_at, updated_at) VALUES (?, ?, ?, ?, 'active', ?, ?, ?, ?)`,
		teamID, username, displayName, role, strings.TrimSpace(department), bandwidthLimitMbps, now, now,
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return User{}, ErrConflict
		}
		return User{}, err
	}
	userID, err := res.LastInsertId()
	if err != nil {
		return User{}, err
	}
	if _, err := tx.Exec(
		`INSERT INTO user_identities (user_id, provider, provider_uid, secret_hash, created_at, updated_at) VALUES (?, 'password', ?, ?, ?, ?)`,
		userID, username, string(hash), now, now,
	); err != nil {
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return User{
		ID:                 userID,
		TeamID:             teamID,
		Username:           username,
		DisplayName:        displayName,
		Role:               role,
		Status:             "active",
		Department:         strings.TrimSpace(department),
		BandwidthLimitMbps: bandwidthLimitMbps,
		CreatedAt:          now,
	}, nil
}

func (s *Store) ListUsers(teamID int64) ([]User, error) {
	rows, err := s.db.Query(`
		SELECT id, team_id, username, display_name, role, status, department, bandwidth_limit_mbps, created_at
		FROM users
		WHERE team_id = ?
		ORDER BY id ASC
	`, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := make([]User, 0)
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.TeamID, &u.Username, &u.DisplayName, &u.Role, &u.Status, &u.Department, &u.BandwidthLimitMbps, &u.CreatedAt); err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// KickUser disables the user, revokes all sessions and active leases, and bumps
// config_version on all affected NC nodes so gateway-agent removes their WireGuard peers.
func (s *Store) KickUser(teamID, targetUserID, actorUserID int64, reason string) (int, error) {
	now := nowUnix()
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRow(`SELECT COUNT(1) FROM users WHERE id = ? AND team_id = ?`, targetUserID, teamID).Scan(&exists); err != nil {
		return 0, err
	}
	if exists == 0 {
		return 0, ErrNotFound
	}

	if _, err := tx.Exec(`UPDATE users SET status = 'disabled', updated_at = ? WHERE id = ? AND team_id = ?`, now, targetUserID, teamID); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, targetUserID); err != nil {
		return 0, err
	}

	rows, err := tx.Query(`SELECT DISTINCT nc_node_id FROM leases WHERE user_id = ? AND status = 'active'`, targetUserID)
	if err != nil {
		return 0, err
	}
	var ncIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ncIDs = append(ncIDs, id)
	}
	rows.Close()

	if _, err := tx.Exec(`UPDATE leases SET status = 'revoked', updated_at = ? WHERE user_id = ? AND status = 'active'`, now, targetUserID); err != nil {
		return 0, err
	}
	for _, ncID := range ncIDs {
		if _, err := tx.Exec(`UPDATE nodes SET config_version = config_version + 1, updated_at = ? WHERE id = ?`, now, ncID); err != nil {
			return 0, err
		}
	}
	// Also bump all team NC nodes if the user had no active lease recorded yet, ensuring consistency.
	if len(ncIDs) == 0 {
		if _, err := tx.Exec(`UPDATE nodes SET config_version = config_version + 1, updated_at = ? WHERE team_id = ? AND role = 'nc'`, now, teamID); err != nil {
			return 0, err
		}
	}

	detail := fmt.Sprintf("actor=%d target=%d reason=%s", actorUserID, targetUserID, strings.TrimSpace(reason))
	if _, err := tx.Exec(
		`INSERT INTO audit_logs (team_id, user_id, exit_id, platform, action, detail, created_at) VALUES (?, ?, 0, '', 'kick_user', ?, ?)`,
		teamID, targetUserID, detail, now,
	); err != nil {
		return 0, err
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(ncIDs), nil
}

func (s *Store) RecordAudit(teamID, userID, exitID int64, platform, action, detail string) error {
	return s.RecordAuditWithIP(teamID, userID, exitID, platform, "", action, detail)
}

func (s *Store) RecordAuditWithIP(teamID, userID, exitID int64, platform, clientIP, action, detail string) error {
	_, err := s.db.Exec(
		`INSERT INTO audit_logs (team_id, user_id, exit_id, platform, client_ip, action, detail, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		teamID, userID, exitID, strings.TrimSpace(platform), strings.TrimSpace(clientIP), strings.TrimSpace(action), strings.TrimSpace(detail), nowUnix(),
	)
	return err
}

func (s *Store) ListAuditLogs(teamID int64, limit int) ([]AuditLog, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`
		SELECT id, team_id, user_id, exit_id, platform, client_ip, action, detail, created_at
		FROM audit_logs
		WHERE team_id = ?
		ORDER BY id DESC
		LIMIT ?
	`, teamID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	logs := make([]AuditLog, 0)
	for rows.Next() {
		var l AuditLog
		if err := rows.Scan(&l.ID, &l.TeamID, &l.UserID, &l.ExitID, &l.Platform, &l.ClientIP, &l.Action, &l.Detail, &l.CreatedAt); err != nil {
			return nil, err
		}
		logs = append(logs, l)
	}
	return logs, rows.Err()
}

func (s *Store) UpdateTeamCompliance(teamID int64, companyName, creditCode, kycStatus, routingMode, businessPacks string, blockWebRTCStun *bool) (Team, error) {
	now := nowUnix()
	var t Team
	var blockInt int
	err := s.db.QueryRow(`
		SELECT id, name, company_name, credit_code, kyc_status, agreement_signed_at,
		       plan, allowed_platforms, max_seats, max_exits, routing_mode, business_packs, block_webrtc_stun, created_at
		FROM teams WHERE id = ?
	`, teamID).Scan(
		&t.ID, &t.Name, &t.CompanyName, &t.CreditCode, &t.KYCStatus, &t.AgreementSignedAt,
		&t.Plan, &t.AllowedPlatforms, &t.MaxSeats, &t.MaxExits, &t.RoutingMode, &t.BusinessPacks, &blockInt, &t.CreatedAt,
	)
	if err != nil {
		return Team{}, err
	}
	t.BlockWebRTCStun = blockInt != 0

	if strings.TrimSpace(companyName) != "" {
		t.CompanyName = strings.TrimSpace(companyName)
	}
	if strings.TrimSpace(creditCode) != "" {
		t.CreditCode = strings.TrimSpace(creditCode)
	}
	switch strings.ToLower(strings.TrimSpace(kycStatus)) {
	case "pending", "approved", "rejected":
		t.KYCStatus = strings.ToLower(strings.TrimSpace(kycStatus))
		if t.KYCStatus == "approved" && t.AgreementSignedAt == 0 {
			t.AgreementSignedAt = now
		}
	}
	switch strings.ToLower(strings.TrimSpace(routingMode)) {
	case "whitelist_only", "cn_direct", "global":
		t.RoutingMode = strings.ToLower(strings.TrimSpace(routingMode))
	}
	if strings.TrimSpace(businessPacks) != "" {
		t.BusinessPacks = strings.TrimSpace(businessPacks)
	}
	if blockWebRTCStun != nil {
		t.BlockWebRTCStun = *blockWebRTCStun
	}
	blockVal := 0
	if t.BlockWebRTCStun {
		blockVal = 1
	}

	if _, err := s.db.Exec(`
		UPDATE teams
		SET company_name = ?, credit_code = ?, kyc_status = ?, agreement_signed_at = ?,
		    routing_mode = ?, business_packs = ?, block_webrtc_stun = ?, updated_at = ?
		WHERE id = ?
	`, t.CompanyName, t.CreditCode, t.KYCStatus, t.AgreementSignedAt, t.RoutingMode, t.BusinessPacks, blockVal, now, teamID); err != nil {
		return Team{}, err
	}
	return t, nil
}

func (s *Store) issueTokens(userID int64, platform string) (IssuedTokens, error) {
	access, err := randomHex(32)
	if err != nil {
		return IssuedTokens{}, err
	}
	refresh, err := randomHex(32)
	if err != nil {
		return IssuedTokens{}, err
	}
	now := nowUnix()
	tx, err := s.db.Begin()
	if err != nil {
		return IssuedTokens{}, err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(
		`INSERT INTO sessions (token_hash, user_id, kind, platform, expires_at, created_at) VALUES (?, ?, 'access', ?, ?, ?)`,
		hashToken(access), userID, platform, now+int64(AccessTTL.Seconds()), now,
	); err != nil {
		return IssuedTokens{}, err
	}
	if _, err := tx.Exec(
		`INSERT INTO sessions (token_hash, user_id, kind, platform, expires_at, created_at) VALUES (?, ?, 'refresh', ?, ?, ?)`,
		hashToken(refresh), userID, platform, now+int64(RefreshTTL.Seconds()), now,
	); err != nil {
		return IssuedTokens{}, err
	}
	if err := tx.Commit(); err != nil {
		return IssuedTokens{}, err
	}
	return IssuedTokens{
		AccessToken:  access,
		RefreshToken: refresh,
		ExpireIn:     int(AccessTTL.Seconds()),
	}, nil
}

func normalizePlan(plan string) string {
	switch strings.ToLower(strings.TrimSpace(plan)) {
	case "pro":
		return "pro"
	default:
		return "free"
	}
}

func planDefaults(plan string) (allowedPlatforms string, maxSeats int, maxExits int) {
	if plan == "pro" {
		return "windows,macos,android,ios", 50, 50
	}
	return "windows", 2, 2
}

func normalizePlatform(platform string) string {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "windows", "macos", "android", "ios", "linux":
		return strings.ToLower(strings.TrimSpace(platform))
	default:
		return "windows"
	}
}
